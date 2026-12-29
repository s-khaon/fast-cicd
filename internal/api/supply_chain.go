// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/authz"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

const (
	attestationAlgorithm      = "Ed25519"
	sbomFormatCycloneDX       = "cyclonedx-json"
	maxSBOMBytes              = 300 << 10
	maxSBOMComponentCount     = 1000
	attestationStatusSigned   = "VERIFIED"
	attestationStatusInvalid  = "INVALID"
	attestationStatusUnsigned = "UNSIGNED"
)

// artifactAttestationPayload 是签名覆盖的规范化证明载荷。
type artifactAttestationPayload struct {
	Version            int      `json:"version"`
	ArtifactID         string   `json:"artifact_id"`
	BuildID            string   `json:"build_id"`
	SpaceID            string   `json:"space_id"`
	ProjectID          string   `json:"project_id"`
	Registry           string   `json:"registry"`
	Repository         string   `json:"repository"`
	Digest             string   `json:"digest"`
	Tags               []string `json:"tags"`
	DockerfilePath     string   `json:"dockerfile_path"`
	CommitSHA          string   `json:"commit_sha"`
	Ref                string   `json:"ref"`
	RunnerID           string   `json:"runner_id"`
	SBOMFormat         string   `json:"sbom_format"`
	SBOMDigest         string   `json:"sbom_digest"`
	SBOMComponentCount int      `json:"sbom_component_count"`
	SignedAt           string   `json:"signed_at"`
}

func canonicalAttestationPayload(a model.ImageArtifact, b model.Build, signedAt time.Time) ([]byte, error) {
	tags := a.Tags
	if tags == nil {
		tags = []string{}
	}
	payload := artifactAttestationPayload{
		Version:            1,
		ArtifactID:         a.ID.String(),
		BuildID:            a.BuildID.String(),
		SpaceID:            b.SpaceID.String(),
		ProjectID:          b.ProjectID.String(),
		Registry:           a.Registry,
		Repository:         a.Repository,
		Digest:             a.Digest,
		Tags:               tags,
		DockerfilePath:     a.DockerfilePath,
		CommitSHA:          b.CommitSHA,
		Ref:                b.Ref,
		RunnerID:           b.RunnerID,
		SBOMFormat:         a.SBOMFormat,
		SBOMDigest:         a.SBOMDigest,
		SBOMComponentCount: a.SBOMComponentCount,
		SignedAt:           signedAt.UTC().Format(time.RFC3339),
	}
	return json.Marshal(payload)
}

// attestationKeyMaterial 从会话密钥做域分离派生出稳定的 Ed25519 签名密钥。
// 同部署的所有副本共享同一 SESSION_SECRET，因此签名与验签结果一致；轮换密钥会使旧签名失效。
func (s *Server) attestationKeyMaterial() (ed25519.PrivateKey, string, string) {
	seedInput := make([]byte, 0, len(s.cfg.SessionSecret)+40)
	seedInput = append(seedInput, "fast-cicd-artifact-attestation-ed25519-v1\x00"...)
	seedInput = append(seedInput, s.cfg.SessionSecret...)
	seed := sha256.Sum256(seedInput)
	priv := ed25519.NewKeyFromSeed(seed[:])
	pub := priv.Public().(ed25519.PublicKey)
	sum := sha256.Sum256(pub)
	fingerprint := "sha256:" + hex.EncodeToString(sum[:])
	keyID := hex.EncodeToString(sum[:8])
	return priv, keyID, fingerprint
}

// signArtifactAttestation 为镜像产物生成 Ed25519 证明并写入模型字段。
func (s *Server) signArtifactAttestation(a *model.ImageArtifact, b model.Build, at time.Time) error {
	signedAt := at.UTC().Truncate(time.Second)
	payload, err := canonicalAttestationPayload(*a, b, signedAt)
	if err != nil {
		return err
	}
	priv, keyID, _ := s.attestationKeyMaterial()
	signature := ed25519.Sign(priv, payload)
	a.AttestationAlgorithm = attestationAlgorithm
	a.AttestationKeyID = keyID
	a.AttestationSignature = base64.StdEncoding.EncodeToString(signature)
	a.AttestationPayload = payload
	a.SignedAt = &signedAt
	a.AttestationStatus = attestationStatusSigned
	return nil
}

// verifyArtifactAttestation 校验证明载荷与当前产物元数据一致，并验证 Ed25519 签名。
func (s *Server) verifyArtifactAttestation(a model.ImageArtifact, b model.Build) (bool, string) {
	if len(a.AttestationSignature) == 0 || len(a.AttestationPayload) == 0 || a.SignedAt == nil {
		return false, "产物尚未签名"
	}
	if a.AttestationAlgorithm != attestationAlgorithm {
		return false, "不支持的签名算法"
	}
	canonical, err := canonicalAttestationPayload(a, b, *a.SignedAt)
	if err != nil {
		return false, "证明载荷无法规范化"
	}
	// 载荷列是 JSONB，落库后会按数据库规则重排键顺序并格式化空白，
	// 因此不能用原始字节与 canonical 比较；先按结构比对，再对规范化字节验签。
	var stored, want artifactAttestationPayload
	dec := json.NewDecoder(bytes.NewReader(a.AttestationPayload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&stored); err != nil {
		return false, "证明载荷无法解析"
	}
	if err := json.Unmarshal(canonical, &want); err != nil {
		return false, "证明载荷无法规范化"
	}
	if !reflect.DeepEqual(stored, want) {
		return false, "证明载荷与产物元数据不一致"
	}
	priv, keyID, _ := s.attestationKeyMaterial()
	if a.AttestationKeyID != keyID {
		return false, "签名密钥不匹配（可能已轮换）"
	}
	signature, err := base64.StdEncoding.DecodeString(a.AttestationSignature)
	if err != nil {
		return false, "签名编码非法"
	}
	pub := priv.Public().(ed25519.PublicKey)
	if !ed25519.Verify(pub, canonical, signature) {
		return false, "签名校验失败"
	}
	return true, ""
}

func (s *Server) enrichArtifactAttestationStatus(artifacts []model.ImageArtifact, build model.Build) []model.ImageArtifact {
	for i := range artifacts {
		if len(artifacts[i].AttestationSignature) == 0 {
			artifacts[i].AttestationStatus = attestationStatusUnsigned
			continue
		}
		if ok, _ := s.verifyArtifactAttestation(artifacts[i], build); ok {
			artifacts[i].AttestationStatus = attestationStatusSigned
		} else {
			artifacts[i].AttestationStatus = attestationStatusInvalid
		}
	}
	return artifacts
}

type sbomMeta struct {
	BOMFormat  string            `json:"bomFormat"`
	Components []json.RawMessage `json:"components"`
}

// validateArtifactSBOM 校验 Runner 上报的 CycloneDX SBOM，返回压缩后的内容、摘要与组件数。
// 未上报 SBOM 时返回空值（兼容旧 Runner），不阻断构建结果落库。
func validateArtifactSBOM(format string, raw json.RawMessage) (normalized []byte, outFormat, digest string, count int, err error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, "", "", 0, nil
	}
	if len(raw) > maxSBOMBytes {
		return nil, "", "", 0, errors.New("SBOM 超过 300KiB 限制")
	}
	format = strings.ToLower(strings.TrimSpace(format))
	if format == "" {
		format = sbomFormatCycloneDX
	}
	if format != sbomFormatCycloneDX {
		return nil, "", "", 0, errors.New("仅支持 cyclonedx-json 格式 SBOM")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return nil, "", "", 0, errors.New("SBOM 不是合法 JSON")
	}
	normalized = compact.Bytes()
	var meta sbomMeta
	if err := json.Unmarshal(normalized, &meta); err != nil {
		return nil, "", "", 0, errors.New("SBOM 内容无法解析")
	}
	if meta.BOMFormat != "CycloneDX" {
		return nil, "", "", 0, errors.New("SBOM 缺少 bomFormat=CycloneDX")
	}
	if len(meta.Components) > maxSBOMComponentCount {
		return nil, "", "", 0, errors.New("SBOM 组件数超过上限")
	}
	sum := sha256.Sum256(normalized)
	return normalized, format, "sha256:" + hex.EncodeToString(sum[:]), len(meta.Components), nil
}

// handleSupplyChainPublicKey 公开当前产物签名公钥，便于外部系统离线验签。
func (s *Server) handleSupplyChainPublicKey(w http.ResponseWriter, r *http.Request) {
	priv, keyID, fingerprint := s.attestationKeyMaterial()
	pub := priv.Public().(ed25519.PublicKey)
	writeJSON(w, http.StatusOK, map[string]any{
		"algorithm":   attestationAlgorithm,
		"key_id":      keyID,
		"public_key":  base64.StdEncoding.EncodeToString(pub),
		"fingerprint": fingerprint,
	})
}

type artifactAttestationView struct {
	Algorithm     string          `json:"algorithm"`
	KeyID         string          `json:"key_id"`
	PublicKey     string          `json:"public_key"`
	Fingerprint   string          `json:"fingerprint"`
	SignedAt      *time.Time      `json:"signed_at,omitempty"`
	Payload       json.RawMessage `json:"payload,omitempty"`
	PayloadDigest string          `json:"payload_digest,omitempty"`
	Signature     string          `json:"signature,omitempty"`
	Valid         bool            `json:"valid"`
	Status        string          `json:"status"`
	Reason        string          `json:"reason,omitempty"`
}

type artifactSBOMView struct {
	Format         string          `json:"format"`
	Digest         string          `json:"digest"`
	ComponentCount int             `json:"component_count"`
	Content        json.RawMessage `json:"content"`
}

// handleArtifactAttestation 返回镜像产物的证明、公钥、验签结果与完整 SBOM 内容。
func (s *Server) handleArtifactAttestation(w http.ResponseWriter, r *http.Request) {
	build, _, ok := s.authorizeBuild(w, r, authz.BuildRead, "build.read")
	if !ok {
		return
	}
	aid, err := uuid.Parse(chiURLParam(r, "aid"))
	if err != nil {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	artifact, err := s.store.GetImageArtifact(r.Context(), aid)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	if artifact.BuildID != build.ID {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	priv, keyID, fingerprint := s.attestationKeyMaterial()
	pub := priv.Public().(ed25519.PublicKey)
	verified, reason := s.verifyArtifactAttestation(artifact, build)
	status := attestationStatusUnsigned
	if len(artifact.AttestationSignature) > 0 {
		status = attestationStatusInvalid
		if verified {
			status = attestationStatusSigned
		}
	}
	view := artifactAttestationView{
		Algorithm:   artifact.AttestationAlgorithm,
		KeyID:       keyID,
		PublicKey:   base64.StdEncoding.EncodeToString(pub),
		Fingerprint: fingerprint,
		SignedAt:    artifact.SignedAt,
		Signature:   artifact.AttestationSignature,
		Valid:       verified,
		Status:      status,
		Reason:      reason,
	}
	if view.Algorithm == "" {
		view.Algorithm = attestationAlgorithm
	}
	if len(artifact.AttestationPayload) > 0 {
		payload := artifact.AttestationPayload
		if verified && artifact.SignedAt != nil {
			if canonical, err := canonicalAttestationPayload(artifact, build, *artifact.SignedAt); err == nil {
				payload = canonical
			}
		}
		view.Payload = payload
		sum := sha256.Sum256(payload)
		view.PayloadDigest = "sha256:" + hex.EncodeToString(sum[:])
	}
	var sbom *artifactSBOMView
	if len(artifact.SBOMJSON) > 0 {
		sbom = &artifactSBOMView{
			Format:         artifact.SBOMFormat,
			Digest:         artifact.SBOMDigest,
			ComponentCount: artifact.SBOMComponentCount,
			Content:        artifact.SBOMJSON,
		}
	}
	artifact.AttestationStatus = status
	writeJSON(w, http.StatusOK, map[string]any{
		"artifact":    artifact,
		"attestation": view,
		"sbom":        sbom,
	})
}
