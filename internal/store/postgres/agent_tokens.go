// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

func encodeAgentToken(token model.AgentToken) (scopes, projects, envs []byte, err error) {
	scopeList := token.Scopes
	if scopeList == nil {
		scopeList = []string{}
	}
	projectList := token.ProjectIDs
	if projectList == nil {
		projectList = []uuid.UUID{}
	}
	envList := token.EnvironmentNames
	if envList == nil {
		envList = []string{}
	}
	if scopes, err = json.Marshal(scopeList); err != nil {
		return nil, nil, nil, err
	}
	if projects, err = json.Marshal(projectList); err != nil {
		return nil, nil, nil, err
	}
	if envs, err = json.Marshal(envList); err != nil {
		return nil, nil, nil, err
	}
	return scopes, projects, envs, nil
}

func scanAgentToken(row interface{ Scan(...any) error }) (model.AgentToken, error) {
	var t model.AgentToken
	var scopes, projects, envs []byte
	err := row.Scan(
		&t.ID, &t.SpaceID, &t.Name, &t.TokenPrefix, &t.SecretHash, &t.RoleID,
		&scopes, &projects, &envs, &t.ExpiresAt, &t.RevokedAt, &t.LastUsedAt,
		&t.CreatedBy, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return t, mapErr(err)
	}
	_ = json.Unmarshal(scopes, &t.Scopes)
	_ = json.Unmarshal(projects, &t.ProjectIDs)
	_ = json.Unmarshal(envs, &t.EnvironmentNames)
	if t.Scopes == nil {
		t.Scopes = []string{}
	}
	if t.ProjectIDs == nil {
		t.ProjectIDs = []uuid.UUID{}
	}
	if t.EnvironmentNames == nil {
		t.EnvironmentNames = []string{}
	}
	return t, nil
}

const agentTokenColumns = `id, space_id, name, token_prefix, secret_hash, role_id,
	scopes, project_ids, environment_names, expires_at, revoked_at, last_used_at,
	created_by, created_at, updated_at`

func (p *Postgres) CreateAgentToken(ctx context.Context, token model.AgentToken) (model.AgentToken, error) {
	scopes, projects, envs, err := encodeAgentToken(token)
	if err != nil {
		return model.AgentToken{}, err
	}
	_, err = p.pool.Exec(ctx, `
		INSERT INTO agent_tokens (id, space_id, name, token_prefix, secret_hash, role_id,
			scopes, project_ids, environment_names, expires_at, created_by, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		token.ID, token.SpaceID, token.Name, token.TokenPrefix, token.SecretHash, token.RoleID,
		scopes, projects, envs, token.ExpiresAt, token.CreatedBy, token.CreatedAt, token.UpdatedAt)
	if err != nil {
		return model.AgentToken{}, mapErr(err)
	}
	return p.GetAgentToken(ctx, token.ID)
}

func (p *Postgres) GetAgentToken(ctx context.Context, tokenID uuid.UUID) (model.AgentToken, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+agentTokenColumns+` FROM agent_tokens WHERE id = $1`, tokenID)
	return scanAgentToken(row)
}

func (p *Postgres) ListAgentTokens(ctx context.Context, spaceID uuid.UUID) ([]model.AgentToken, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+agentTokenColumns+` FROM agent_tokens WHERE space_id = $1 ORDER BY created_at DESC`, spaceID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.AgentToken{}
	for rows.Next() {
		t, err := scanAgentToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, mapErr(rows.Err())
}

func (p *Postgres) ListAgentTokensByCreator(ctx context.Context, creatorID uuid.UUID) ([]model.AgentToken, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+agentTokenColumns+` FROM agent_tokens WHERE created_by = $1 ORDER BY created_at DESC`, creatorID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.AgentToken{}
	for rows.Next() {
		t, err := scanAgentToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, mapErr(rows.Err())
}

func (p *Postgres) RevokeAgentTokenByCreator(ctx context.Context, tokenID, creatorID uuid.UUID, at time.Time) (model.AgentToken, error) {
	current, err := p.GetAgentToken(ctx, tokenID)
	if err != nil {
		return model.AgentToken{}, err
	}
	if current.CreatedBy != creatorID {
		return model.AgentToken{}, store.ErrNotFound
	}
	if current.RevokedAt != nil {
		return current, nil
	}
	row := p.pool.QueryRow(ctx, `
		UPDATE agent_tokens SET revoked_at = $3, updated_at = $3
		WHERE id = $2 AND created_by = $1 AND revoked_at IS NULL
		RETURNING `+agentTokenColumns, creatorID, tokenID, at)
	return scanAgentToken(row)
}

func (p *Postgres) RevokeAgentToken(ctx context.Context, spaceID, tokenID uuid.UUID, at time.Time) (model.AgentToken, error) {
	current, err := p.GetAgentToken(ctx, tokenID)
	if err != nil {
		return model.AgentToken{}, err
	}
	if current.SpaceID != spaceID {
		return model.AgentToken{}, store.ErrNotFound
	}
	if current.RevokedAt != nil {
		return current, nil
	}
	row := p.pool.QueryRow(ctx, `
		UPDATE agent_tokens SET revoked_at = $3, updated_at = $3
		WHERE id = $2 AND space_id = $1 AND revoked_at IS NULL
		RETURNING `+agentTokenColumns, spaceID, tokenID, at)
	return scanAgentToken(row)
}

func (p *Postgres) TouchAgentToken(ctx context.Context, tokenID uuid.UUID, at time.Time) error {
	_, err := p.pool.Exec(ctx, `UPDATE agent_tokens SET last_used_at = $2 WHERE id = $1`, tokenID, at)
	return mapErr(err)
}

func scanIdempotency(row interface{ Scan(...any) error }) (store.IdempotencyRecord, error) {
	var rec store.IdempotencyRecord
	var status *int
	err := row.Scan(&rec.TokenID, &rec.Method, &rec.Path, &rec.Key, &rec.RequestHash,
		&rec.State, &status, &rec.ResponseContentType, &rec.ResponseBody, &rec.CreatedAt, &rec.ExpiresAt)
	if err != nil {
		return rec, mapErr(err)
	}
	if status != nil {
		rec.ResponseStatus = *status
	}
	return rec, nil
}

func (p *Postgres) BeginIdempotency(ctx context.Context, rec store.IdempotencyRecord) (*store.IdempotencyRecord, bool, error) {
	for attempt := 0; attempt < 2; attempt++ {
		tag, err := p.pool.Exec(ctx, `
			INSERT INTO agent_idempotency (token_id, method, path, idempotency_key, request_hash, state, created_at, expires_at)
			VALUES ($1,$2,$3,$4,$5,'IN_PROGRESS',$6,$7)
			ON CONFLICT (token_id, method, path, idempotency_key) DO NOTHING`,
			rec.TokenID, rec.Method, rec.Path, rec.Key, rec.RequestHash, rec.CreatedAt, rec.ExpiresAt)
		if err != nil {
			return nil, false, mapErr(err)
		}
		if tag.RowsAffected() > 0 {
			return nil, true, nil
		}
		row := p.pool.QueryRow(ctx, `
			SELECT token_id, method, path, idempotency_key, request_hash, state,
				response_status, response_content_type, response_body, created_at, expires_at
			FROM agent_idempotency
			WHERE token_id = $1 AND method = $2 AND path = $3 AND idempotency_key = $4`,
			rec.TokenID, rec.Method, rec.Path, rec.Key)
		existing, err := scanIdempotency(row)
		if err != nil {
			return nil, false, err
		}
		if existing.ExpiresAt.Before(rec.CreatedAt) {
			// 过期记录清理后重试一次插入。
			_, _ = p.pool.Exec(ctx, `
				DELETE FROM agent_idempotency
				WHERE token_id = $1 AND method = $2 AND path = $3 AND idempotency_key = $4`,
				rec.TokenID, rec.Method, rec.Path, rec.Key)
			continue
		}
		return &existing, false, nil
	}
	return nil, false, store.ErrConflict
}

func (p *Postgres) CompleteIdempotency(ctx context.Context, tokenID uuid.UUID, method, path, key string, status int, contentType string, body []byte) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE agent_idempotency
		SET state = 'COMPLETED', response_status = $5, response_content_type = $6, response_body = $7
		WHERE token_id = $1 AND method = $2 AND path = $3 AND idempotency_key = $4`,
		tokenID, method, path, key, status, contentType, body)
	return mapErr(err)
}

func (p *Postgres) DeleteIdempotency(ctx context.Context, tokenID uuid.UUID, method, path, key string) error {
	_, err := p.pool.Exec(ctx, `
		DELETE FROM agent_idempotency
		WHERE token_id = $1 AND method = $2 AND path = $3 AND idempotency_key = $4`,
		tokenID, method, path, key)
	return mapErr(err)
}
