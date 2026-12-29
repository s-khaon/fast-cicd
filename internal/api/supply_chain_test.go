// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

func TestSupplyChainAttestationAndTamperDetection(t *testing.T) {
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, &stubProvider{})
	h := srv.Handler()

	build := model.Build{
		ID: uuid.New(), SpaceID: spaceID, ProjectID: uuid.New(),
		Status: model.BuildSucceeded, CommitSHA: "abcdef123456", Ref: "main", RunnerID: "r1",
	}
	st.builds[build.ID] = build
	artifact, err := st.InsertImageArtifact(context.Background(), model.ImageArtifact{
		BuildID:            build.ID,
		Registry:           "harbor.example.com",
		Repository:         "team/demo",
		Tag:                "v1",
		Tags:               []string{"v1"},
		DockerfilePath:     "Dockerfile",
		Digest:             "sha256:3333333333333333333333333333333333333333333333333333333333333333",
		SBOMFormat:         sbomFormatCycloneDX,
		SBOMDigest:         "sha256:4444444444444444444444444444444444444444444444444444444444444444",
		SBOMComponentCount: 1,
		SBOMJSON:           json.RawMessage(`{"bomFormat":"CycloneDX","specVersion":"1.5","version":1,"components":[{"type":"library","name":"lodash","version":"4.17.21","purl":"pkg:npm/lodash@4.17.21"}]}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.signArtifactAttestation(&artifact, build, time.Unix(1700000000, 0)); err != nil {
		t.Fatal(err)
	}
	artifact, err = st.UpdateImageArtifactAttestation(context.Background(), artifact)
	if err != nil {
		t.Fatal(err)
	}

	// 公钥端点无需登录，便于外部系统离线验签。
	rec := doRequest(t, h, http.MethodGet, "/api/v1/supply-chain/public-key", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("public key = %d body=%s", rec.Code, rec.Body.String())
	}
	var pub struct {
		Algorithm   string `json:"algorithm"`
		KeyID       string `json:"key_id"`
		PublicKey   string `json:"public_key"`
		Fingerprint string `json:"fingerprint"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pub); err != nil {
		t.Fatal(err)
	}
	if pub.Algorithm != attestationAlgorithm || pub.KeyID != artifact.AttestationKeyID || pub.PublicKey == "" || pub.Fingerprint == "" {
		t.Fatalf("public key = %+v artifact key_id=%s", pub, artifact.AttestationKeyID)
	}

	// 构建详情带出产物的签名校验状态与 SBOM 摘要。
	rec = doRequest(t, h, http.MethodGet, "/api/v1/builds/"+build.ID.String(), nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("get build = %d body=%s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Artifacts []model.ImageArtifact `json:"artifacts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Artifacts) != 1 || detail.Artifacts[0].AttestationStatus != attestationStatusSigned {
		t.Fatalf("detail artifacts = %+v", detail.Artifacts)
	}

	rec = doRequest(t, h, http.MethodGet, "/api/v1/builds/"+build.ID.String()+"/artifacts/"+artifact.ID.String()+"/attestation", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("attestation = %d body=%s", rec.Code, rec.Body.String())
	}
	var att struct {
		Artifact    model.ImageArtifact     `json:"artifact"`
		Attestation artifactAttestationView `json:"attestation"`
		SBOM        *artifactSBOMView       `json:"sbom"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &att); err != nil {
		t.Fatal(err)
	}
	if !att.Attestation.Valid || att.Attestation.Status != attestationStatusSigned || att.Attestation.Signature == "" ||
		att.Attestation.PublicKey != pub.PublicKey || !strings.HasPrefix(att.Attestation.PayloadDigest, "sha256:") {
		t.Fatalf("attestation = %+v", att.Attestation)
	}
	if att.SBOM == nil || att.SBOM.ComponentCount != 1 || att.SBOM.Format != sbomFormatCycloneDX || len(att.SBOM.Content) == 0 {
		t.Fatalf("sbom = %+v", att.SBOM)
	}
	pubRaw, _ := base64.StdEncoding.DecodeString(att.Attestation.PublicKey)
	sigRaw, _ := base64.StdEncoding.DecodeString(att.Attestation.Signature)
	if !ed25519.Verify(ed25519.PublicKey(pubRaw), att.Attestation.Payload, sigRaw) {
		t.Fatalf("attestation payload returned by API must verify with signature: %s", att.Attestation.Payload)
	}

	// 篡改产物 digest 后，签名载荷与元数据不一致，验签必须失败。
	tampered := artifact
	tampered.Digest = "sha256:5555555555555555555555555555555555555555555555555555555555555555"
	if _, err := st.UpdateImageArtifactAttestation(context.Background(), tampered); err != nil {
		t.Fatal(err)
	}
	rec = doRequest(t, h, http.MethodGet, "/api/v1/builds/"+build.ID.String()+"/artifacts/"+artifact.ID.String()+"/attestation", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("tampered attestation = %d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &att); err != nil {
		t.Fatal(err)
	}
	if att.Attestation.Valid || att.Attestation.Status != attestationStatusInvalid || !strings.Contains(att.Attestation.Reason, "不一致") {
		t.Fatalf("tampered attestation = %+v", att.Attestation)
	}
}

func TestValidateArtifactSBOM(t *testing.T) {
	if raw, format, digest, count, err := validateArtifactSBOM("", nil); err != nil || raw != nil || format != "" || digest != "" || count != 0 {
		t.Fatalf("empty sbom = %v %q %q %d %v", raw, format, digest, count, err)
	}
	valid := json.RawMessage(`{ "bomFormat": "CycloneDX", "specVersion": "1.5", "components": [{"type":"library"}, {"type":"library"}] }`)
	raw, format, digest, count, err := validateArtifactSBOM("", valid)
	if err != nil || format != sbomFormatCycloneDX || count != 2 || !strings.HasPrefix(digest, "sha256:") || len(raw) == 0 {
		t.Fatalf("valid sbom = %q %q %d %v", format, digest, count, err)
	}
	if _, _, _, _, err := validateArtifactSBOM("cyclonedx-json", json.RawMessage(`{"bomFormat":"SPDX"}`)); err == nil {
		t.Fatal("expected bomFormat validation error")
	}
	if _, _, _, _, err := validateArtifactSBOM("spdx", valid); err == nil {
		t.Fatal("expected unsupported format error")
	}
	if _, _, _, _, err := validateArtifactSBOM("cyclonedx-json", json.RawMessage(`{broken`)); err == nil {
		t.Fatal("expected json error")
	}
}

// TestArtifactAttestationSurvivesJSONBNormalization 模拟 PostgreSQL JSONB 对载荷
// 键顺序与空白进行规范化后的回读，验签仍需通过，且 API 返回可直接离线验签的规范化载荷。
func TestArtifactAttestationSurvivesJSONBNormalization(t *testing.T) {
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, &stubProvider{})
	h := srv.Handler()

	build := model.Build{
		ID: uuid.New(), SpaceID: spaceID, ProjectID: uuid.New(),
		Status: model.BuildSucceeded, CommitSHA: "abcdef123456", Ref: "main", RunnerID: "r1",
	}
	st.builds[build.ID] = build
	artifact, err := st.InsertImageArtifact(context.Background(), model.ImageArtifact{
		BuildID:            build.ID,
		Registry:           "harbor.example.com",
		Repository:         "team/demo",
		Tag:                "v1",
		Tags:               []string{"v1"},
		DockerfilePath:     "Dockerfile",
		Digest:             "sha256:3333333333333333333333333333333333333333333333333333333333333333",
		SBOMFormat:         sbomFormatCycloneDX,
		SBOMDigest:         "sha256:4444444444444444444444444444444444444444444444444444444444444444",
		SBOMComponentCount: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.signArtifactAttestation(&artifact, build, time.Unix(1700000000, 0)); err != nil {
		t.Fatal(err)
	}
	// 模拟 JSONB 落库后的重排与格式化。
	var decoded map[string]any
	if err := json.Unmarshal(artifact.AttestationPayload, &decoded); err != nil {
		t.Fatal(err)
	}
	normalized, err := json.MarshalIndent(decoded, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	artifact.AttestationPayload = normalized
	if artifact, err = st.UpdateImageArtifactAttestation(context.Background(), artifact); err != nil {
		t.Fatal(err)
	}

	rec := doRequest(t, h, http.MethodGet, "/api/v1/builds/"+build.ID.String()+"/artifacts/"+artifact.ID.String()+"/attestation", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("attestation = %d body=%s", rec.Code, rec.Body.String())
	}
	var att struct {
		Attestation artifactAttestationView `json:"attestation"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &att); err != nil {
		t.Fatal(err)
	}
	if !att.Attestation.Valid || att.Attestation.Status != attestationStatusSigned {
		t.Fatalf("normalized payload should still verify: %+v", att.Attestation)
	}
	pubRaw, _ := base64.StdEncoding.DecodeString(att.Attestation.PublicKey)
	sigRaw, _ := base64.StdEncoding.DecodeString(att.Attestation.Signature)
	if !ed25519.Verify(ed25519.PublicKey(pubRaw), att.Attestation.Payload, sigRaw) {
		t.Fatalf("API payload must be canonical signed bytes: %s", att.Attestation.Payload)
	}
}
