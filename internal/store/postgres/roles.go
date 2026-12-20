// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

const roleSelect = `
	SELECT id, space_id, name, description, permissions, is_system, created_by, created_at, updated_at
	FROM role`

func scanRole(row pgx.Row) (model.Role, error) {
	var r model.Role
	var perms []byte
	err := row.Scan(&r.ID, &r.SpaceID, &r.Name, &r.Description, &perms, &r.IsSystem, &r.CreatedBy, &r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		return model.Role{}, mapErr(err)
	}
	if len(perms) > 0 {
		if err := json.Unmarshal(perms, &r.Permissions); err != nil {
			return model.Role{}, err
		}
	}
	if r.Permissions == nil {
		r.Permissions = []string{}
	}
	return r, nil
}

func (p *Postgres) ListRoles(ctx context.Context, spaceID uuid.UUID) ([]model.Role, error) {
	rows, err := p.pool.Query(ctx, roleSelect+`
		WHERE space_id IS NULL OR space_id = $1
		ORDER BY is_system DESC, name`, spaceID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.Role{}
	for rows.Next() {
		r, err := scanRole(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *Postgres) GetRole(ctx context.Context, spaceID, roleID uuid.UUID) (model.Role, error) {
	return scanRole(p.pool.QueryRow(ctx, roleSelect+` WHERE id = $1 AND (space_id IS NULL OR space_id = $2)`, roleID, spaceID))
}

func (p *Postgres) GetSystemRole(ctx context.Context, name string) (model.Role, error) {
	return scanRole(p.pool.QueryRow(ctx, roleSelect+` WHERE space_id IS NULL AND name = $1`, name))
}

func (p *Postgres) CreateRole(ctx context.Context, role model.Role) (model.Role, error) {
	perms, err := json.Marshal(role.Permissions)
	if err != nil {
		return model.Role{}, err
	}
	var id uuid.UUID
	err = p.pool.QueryRow(ctx, `
		INSERT INTO role (space_id, name, description, permissions, is_system, created_by)
		VALUES ($1, $2, $3, $4, false, $5)
		RETURNING id`, role.SpaceID, role.Name, role.Description, perms, role.CreatedBy).Scan(&id)
	if err != nil {
		return model.Role{}, mapErr(err)
	}
	return p.GetRole(ctx, *role.SpaceID, id)
}

func (p *Postgres) UpdateRole(ctx context.Context, spaceID, roleID uuid.UUID, name, description string, permissions []string) (model.Role, error) {
	perms, err := json.Marshal(permissions)
	if err != nil {
		return model.Role{}, err
	}
	var id uuid.UUID
	err = p.pool.QueryRow(ctx, `
		UPDATE role SET name = $3, description = $4, permissions = $5, updated_at = now()
		WHERE id = $1 AND space_id = $2 AND is_system = false
		RETURNING id`, roleID, spaceID, name, description, perms).Scan(&id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return model.Role{}, store.ErrRoleNotFound
		}
		return model.Role{}, mapErr(err)
	}
	return p.GetRole(ctx, spaceID, id)
}

func (p *Postgres) DeleteRole(ctx context.Context, spaceID, roleID uuid.UUID) error {
	var assigned int
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM membership WHERE space_id = $1 AND role_id = $2`, spaceID, roleID).Scan(&assigned); err != nil {
		return mapErr(err)
	}
	if assigned > 0 {
		return store.ErrRoleAssigned
	}
	tag, err := p.pool.Exec(ctx, `DELETE FROM role WHERE id = $1 AND space_id = $2 AND is_system = false`, roleID, spaceID)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return store.ErrRoleNotFound
	}
	return nil
}
