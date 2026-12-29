// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

const cliAuthColumns = `id, device_code_hash, user_code, client_name, status, user_id, space_id, role_id,
	scopes, expires_at, approved_at, consumed_at, created_at, updated_at`

func scanCLIAuthRequest(row interface{ Scan(...any) error }) (model.CLIAuthRequest, error) {
	var req model.CLIAuthRequest
	var scopes []byte
	err := row.Scan(
		&req.ID, &req.DeviceCodeHash, &req.UserCode, &req.ClientName, &req.Status,
		&req.UserID, &req.SpaceID, &req.RoleID, &scopes, &req.ExpiresAt,
		&req.ApprovedAt, &req.ConsumedAt, &req.CreatedAt, &req.UpdatedAt,
	)
	if err != nil {
		return req, mapErr(err)
	}
	_ = json.Unmarshal(scopes, &req.Scopes)
	if req.Scopes == nil {
		req.Scopes = []string{}
	}
	return req, nil
}

func encodeStringSlice(in []string) ([]byte, error) {
	if in == nil {
		in = []string{}
	}
	return json.Marshal(in)
}

func (p *Postgres) CreateCLIAuthRequest(ctx context.Context, req model.CLIAuthRequest) (model.CLIAuthRequest, error) {
	row := p.pool.QueryRow(ctx, `
		INSERT INTO cli_auth_request (id, device_code_hash, user_code, client_name, status, expires_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		RETURNING `+cliAuthColumns,
		req.ID, req.DeviceCodeHash, req.UserCode, req.ClientName, req.Status, req.ExpiresAt, req.CreatedAt, req.UpdatedAt)
	return scanCLIAuthRequest(row)
}

func (p *Postgres) GetCLIAuthRequestByUserCode(ctx context.Context, userCode string) (model.CLIAuthRequest, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+cliAuthColumns+` FROM cli_auth_request WHERE user_code = $1`, userCode)
	return scanCLIAuthRequest(row)
}

func (p *Postgres) GetCLIAuthRequestByDeviceCodeHash(ctx context.Context, hash string) (model.CLIAuthRequest, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+cliAuthColumns+` FROM cli_auth_request WHERE device_code_hash = $1`, hash)
	return scanCLIAuthRequest(row)
}

func (p *Postgres) ApproveCLIAuthRequest(ctx context.Context, userCode string, userID, spaceID, roleID uuid.UUID, scopes []string, now time.Time) (model.CLIAuthRequest, error) {
	if _, err := p.GetCLIAuthRequestByUserCode(ctx, userCode); err != nil {
		return model.CLIAuthRequest{}, err
	}
	scopeJSON, err := encodeStringSlice(scopes)
	if err != nil {
		return model.CLIAuthRequest{}, err
	}
	row := p.pool.QueryRow(ctx, `
		UPDATE cli_auth_request
		SET status = 'APPROVED', user_id = $2, space_id = $3, role_id = $4, scopes = $5,
			approved_at = $6, updated_at = $6
		WHERE user_code = $1 AND status = 'PENDING' AND expires_at > $6
		RETURNING `+cliAuthColumns,
		userCode, userID, spaceID, roleID, scopeJSON, now)
	req, err := scanCLIAuthRequest(row)
	if err != nil {
		if isNoRows(err) {
			return model.CLIAuthRequest{}, store.ErrCLIAuthNotPending
		}
		return model.CLIAuthRequest{}, err
	}
	return req, nil
}

func (p *Postgres) DenyCLIAuthRequest(ctx context.Context, userCode string, now time.Time) (model.CLIAuthRequest, error) {
	if _, err := p.GetCLIAuthRequestByUserCode(ctx, userCode); err != nil {
		return model.CLIAuthRequest{}, err
	}
	row := p.pool.QueryRow(ctx, `
		UPDATE cli_auth_request
		SET status = 'DENIED', updated_at = $2
		WHERE user_code = $1 AND status = 'PENDING' AND expires_at > $2
		RETURNING `+cliAuthColumns, userCode, now)
	req, err := scanCLIAuthRequest(row)
	if err != nil {
		if isNoRows(err) {
			return model.CLIAuthRequest{}, store.ErrCLIAuthNotPending
		}
		return model.CLIAuthRequest{}, err
	}
	return req, nil
}

func isNoRows(err error) bool {
	return errors.Is(err, store.ErrNotFound)
}

func (p *Postgres) ConsumeCLIAuthRequest(ctx context.Context, deviceCodeHash string, now time.Time, token model.AgentToken) (model.CLIAuthRequest, model.AgentToken, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return model.CLIAuthRequest{}, model.AgentToken{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	row := tx.QueryRow(ctx, `SELECT `+cliAuthColumns+` FROM cli_auth_request WHERE device_code_hash = $1 FOR UPDATE`, deviceCodeHash)
	req, err := scanCLIAuthRequest(row)
	if err != nil {
		return model.CLIAuthRequest{}, model.AgentToken{}, err
	}
	if req.Status != "APPROVED" || !req.ExpiresAt.After(now) {
		return req, model.AgentToken{}, store.ErrCLIAuthNotPending
	}
	scopes, projects, envs, err := encodeAgentToken(token)
	if err != nil {
		return model.CLIAuthRequest{}, model.AgentToken{}, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO agent_tokens (id, space_id, name, token_prefix, secret_hash, role_id,
			scopes, project_ids, environment_names, expires_at, created_by, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		token.ID, token.SpaceID, token.Name, token.TokenPrefix, token.SecretHash, token.RoleID,
		scopes, projects, envs, token.ExpiresAt, token.CreatedBy, token.CreatedAt, token.UpdatedAt); err != nil {
		return model.CLIAuthRequest{}, model.AgentToken{}, mapErr(err)
	}
	row = tx.QueryRow(ctx, `
		UPDATE cli_auth_request
		SET status = 'CONSUMED', consumed_at = $2, updated_at = $2
		WHERE id = $1
		RETURNING `+cliAuthColumns, req.ID, now)
	req, err = scanCLIAuthRequest(row)
	if err != nil {
		return model.CLIAuthRequest{}, model.AgentToken{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return model.CLIAuthRequest{}, model.AgentToken{}, err
	}
	return req, token, nil
}
