// SPDX-License-Identifier: Apache-2.0

// Package postgres 是 store.Store 的 PostgreSQL 实现。
package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

// Postgres 实现 store.Store。
type Postgres struct {
	pool *pgxpool.Pool
}

// New 建立连接池并完成一次 Ping。
func New(ctx context.Context, databaseURL string) (*Postgres, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("连接数据库: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("数据库不可用: %w", err)
	}
	return &Postgres{pool: pool}, nil
}

// Ping 用于 readiness 探针。
func (p *Postgres) Ping(ctx context.Context) error {
	return p.pool.Ping(ctx)
}

// Close 释放连接池。
func (p *Postgres) Close() {
	p.pool.Close()
}

func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return store.ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return store.ErrConflict
	}
	return err
}

func scanUser(row pgx.Row) (model.User, error) {
	var u model.User
	err := row.Scan(&u.ID, &u.Email, &u.PasswordHash, &u.DisplayName, &u.Status, &u.IsPlatformAdmin, &u.PasswordChangedAt, &u.CreatedAt, &u.UpdatedAt)
	return u, mapErr(err)
}

func (p *Postgres) CreateUser(ctx context.Context, in store.CreateUserParams) (model.User, error) {
	row := p.pool.QueryRow(ctx, `
		INSERT INTO "user" (email, password_hash, display_name)
		VALUES ($1, $2, $3)
		RETURNING id, email, password_hash, display_name, status, is_platform_admin, password_changed_at, created_at, updated_at`,
		in.Email, in.PasswordHash, in.DisplayName)
	return scanUser(row)
}

func (p *Postgres) GetUserByEmail(ctx context.Context, email string) (model.User, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT id, email, password_hash, display_name, status, is_platform_admin, password_changed_at, created_at, updated_at
		FROM "user" WHERE email = $1`, email)
	return scanUser(row)
}

func (p *Postgres) GetUser(ctx context.Context, id uuid.UUID) (model.User, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT id, email, password_hash, display_name, status, is_platform_admin, password_changed_at, created_at, updated_at
		FROM "user" WHERE id = $1`, id)
	return scanUser(row)
}

func (p *Postgres) SetUserPlatformAdmin(ctx context.Context, userID uuid.UUID, admin bool) (model.User, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE "user" SET is_platform_admin = $2, updated_at = now()
		WHERE id = $1
		RETURNING id, email, password_hash, display_name, status, is_platform_admin, password_changed_at, created_at, updated_at`,
		userID, admin)
	return scanUser(row)
}

func (p *Postgres) UpdateUserPassword(ctx context.Context, userID uuid.UUID, passwordHash string, changedAt time.Time) (model.User, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE "user" SET password_hash = $2, password_changed_at = $3, updated_at = now()
		WHERE id = $1
		RETURNING id, email, password_hash, display_name, status, is_platform_admin, password_changed_at, created_at, updated_at`,
		userID, passwordHash, changedAt)
	return scanUser(row)
}

func (p *Postgres) CreatePasswordResetToken(ctx context.Context, userID uuid.UUID, tokenHash string, expiresAt time.Time) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// 同一用户只保留最新一封重置链接：旧链接立即失效。
	if _, err := tx.Exec(ctx, `UPDATE password_reset_token SET used_at=now() WHERE user_id=$1 AND used_at IS NULL`, userID); err != nil {
		return mapErr(err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO password_reset_token (user_id, token_hash, expires_at)
		VALUES ($1,$2,$3)`, userID, tokenHash, expiresAt); err != nil {
		return mapErr(err)
	}
	return tx.Commit(ctx)
}

func (p *Postgres) ConsumePasswordResetToken(ctx context.Context, tokenHash, passwordHash string, now time.Time) (model.User, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return model.User{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var userID uuid.UUID
	var expiresAt time.Time
	var usedAt *time.Time
	if err := tx.QueryRow(ctx, `
		SELECT user_id, expires_at, used_at FROM password_reset_token
		WHERE token_hash=$1 FOR UPDATE`, tokenHash).Scan(&userID, &expiresAt, &usedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return model.User{}, store.ErrPasswordResetInvalid
		}
		return model.User{}, mapErr(err)
	}
	if usedAt != nil || !expiresAt.After(now) {
		return model.User{}, store.ErrPasswordResetInvalid
	}
	row := tx.QueryRow(ctx, `
		UPDATE "user"
		SET password_hash=$2, password_changed_at=$3, updated_at=now()
		WHERE id=$1 AND status='ACTIVE'
		RETURNING id, email, password_hash, display_name, status, is_platform_admin, password_changed_at, created_at, updated_at`,
		userID, passwordHash, now)
	user, err := scanUser(row)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.User{}, store.ErrPasswordResetInvalid
		}
		return model.User{}, err
	}
	// 标记该用户全部未使用令牌为已使用，确保一次性且不能复用。
	if _, err := tx.Exec(ctx, `UPDATE password_reset_token SET used_at=$2 WHERE user_id=$1 AND used_at IS NULL`, userID, now); err != nil {
		return model.User{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return model.User{}, err
	}
	return user, nil
}

func (p *Postgres) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := p.pool.QueryRow(ctx, `SELECT count(*) FROM "user"`).Scan(&n)
	return n, mapErr(err)
}

func (p *Postgres) ListUsers(ctx context.Context) ([]model.User, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id, email, password_hash, display_name, status, is_platform_admin, password_changed_at, created_at, updated_at
		FROM "user" ORDER BY created_at ASC, email ASC`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (p *Postgres) UpdateUserStatus(ctx context.Context, userID uuid.UUID, status string, changedAt time.Time) (model.User, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE "user"
		SET status=$2,
			password_changed_at=CASE WHEN $2='DISABLED' THEN $3 ELSE password_changed_at END,
			updated_at=now()
		WHERE id=$1
		RETURNING id, email, password_hash, display_name, status, is_platform_admin, password_changed_at, created_at, updated_at`,
		userID, status, changedAt)
	return scanUser(row)
}

func (p *Postgres) CreateSpaceWithOwner(ctx context.Context, name, slug, spaceType string, ownerID uuid.UUID) (model.Space, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return model.Space{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var s model.Space
	err = tx.QueryRow(ctx, `
		INSERT INTO space (type, name, slug, owner_user_id)
		VALUES ($1, $2, $3, $4)
		RETURNING id, type, name, slug, owner_user_id, created_at, updated_at`,
		spaceType, name, slug, ownerID).
		Scan(&s.ID, &s.Type, &s.Name, &s.Slug, &s.OwnerUserID, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return model.Space{}, mapErr(err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO membership (space_id, user_id, role, role_id)
		VALUES ($1, $2, 'owner', (SELECT id FROM role WHERE space_id IS NULL AND name = 'owner'))`, s.ID, ownerID); err != nil {
		return model.Space{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return model.Space{}, err
	}
	return s, nil
}

func (p *Postgres) TransferSpaceOwner(ctx context.Context, spaceID, newOwnerID uuid.UUID) (model.Space, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return model.Space{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var currentOwner uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT owner_user_id FROM space WHERE id = $1 FOR UPDATE`, spaceID).Scan(&currentOwner); err != nil {
		return model.Space{}, mapErr(err)
	}
	if currentOwner == newOwnerID {
		return p.GetSpace(ctx, spaceID)
	}
	// 新 owner 必须是空间成员；先校验再调整角色，避免部分变更。
	var newMemberExists bool
	if err := tx.QueryRow(ctx, `
		SELECT true FROM membership WHERE space_id = $1 AND user_id = $2 FOR UPDATE`,
		spaceID, newOwnerID).Scan(&newMemberExists); err != nil {
		return model.Space{}, mapErr(err)
	}
	// 顺序必须是「先降旧 owner、再升新 owner」：
	// membership_one_owner 是 (space_id) WHERE role_id = owner 的唯一部分索引，
	// 先升新 owner 会在同一空间出现两个 owner 而违反唯一键。
	if _, err := tx.Exec(ctx, `
		UPDATE membership m
		SET role = 'admin', role_id = (SELECT id FROM role WHERE space_id IS NULL AND name = 'admin')
		WHERE m.space_id = $1 AND m.user_id = $2`, spaceID, currentOwner); err != nil {
		return model.Space{}, mapErr(err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE membership m
		SET role = 'owner', role_id = (SELECT id FROM role WHERE space_id IS NULL AND name = 'owner')
		WHERE m.space_id = $1 AND m.user_id = $2`, spaceID, newOwnerID); err != nil {
		return model.Space{}, mapErr(err)
	}
	var s model.Space
	err = tx.QueryRow(ctx, `
		UPDATE space SET owner_user_id = $2, updated_at = now()
		WHERE id = $1
		RETURNING id, type, name, slug, owner_user_id, created_at, updated_at`, spaceID, newOwnerID).
		Scan(&s.ID, &s.Type, &s.Name, &s.Slug, &s.OwnerUserID, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return model.Space{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return model.Space{}, err
	}
	return s, nil
}

func (p *Postgres) GetSpace(ctx context.Context, id uuid.UUID) (model.Space, error) {
	var s model.Space
	err := p.pool.QueryRow(ctx, `
		SELECT id, type, name, slug, owner_user_id, created_at, updated_at
		FROM space WHERE id = $1`, id).
		Scan(&s.ID, &s.Type, &s.Name, &s.Slug, &s.OwnerUserID, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return model.Space{}, mapErr(err)
	}
	return s, nil
}

func (p *Postgres) ListSpacesForUser(ctx context.Context, userID uuid.UUID) ([]model.SpaceWithRole, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT s.id, s.type, s.name, s.slug, s.owner_user_id, s.created_at, s.updated_at,
		       r.name, r.id, r.permissions
		FROM space s
		JOIN membership m ON m.space_id = s.id
		JOIN role r ON r.id = COALESCE(m.role_id, (SELECT id FROM role WHERE space_id IS NULL AND name = m.role))
		WHERE m.user_id = $1
		ORDER BY s.created_at`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := []model.SpaceWithRole{}
	for rows.Next() {
		var s model.SpaceWithRole
		var perms []byte
		if err := rows.Scan(&s.ID, &s.Type, &s.Name, &s.Slug, &s.OwnerUserID, &s.CreatedAt, &s.UpdatedAt,
			&s.Role, &s.RoleID, &perms); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(perms, &s.Permissions)
		if s.Permissions == nil {
			s.Permissions = []string{}
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (p *Postgres) GetMembership(ctx context.Context, spaceID, userID uuid.UUID) (model.Membership, error) {
	var m model.Membership
	var perms []byte
	err := p.pool.QueryRow(ctx, `
		SELECT m.id, m.space_id, m.user_id, r.name, r.id, m.created_at, r.permissions
		FROM membership m
		JOIN role r ON r.id = COALESCE(m.role_id, (SELECT id FROM role WHERE space_id IS NULL AND name = m.role))
		WHERE m.space_id = $1 AND m.user_id = $2`, spaceID, userID).
		Scan(&m.ID, &m.SpaceID, &m.UserID, &m.Role, &m.RoleID, &m.CreatedAt, &perms)
	if err != nil {
		return model.Membership{}, mapErr(err)
	}
	_ = json.Unmarshal(perms, &m.Permissions)
	if m.Permissions == nil {
		m.Permissions = []string{}
	}
	return m, nil
}

func (p *Postgres) AddMember(ctx context.Context, spaceID, userID uuid.UUID, role string) (model.Member, error) {
	roleRow, err := p.GetSystemRole(ctx, role)
	if err != nil {
		return model.Member{}, store.ErrRoleNotFound
	}
	return p.AddMemberWithRole(ctx, spaceID, userID, roleRow.ID)
}

func (p *Postgres) AddMemberWithRole(ctx context.Context, spaceID, userID, roleID uuid.UUID) (model.Member, error) {
	var member model.Member
	err := p.pool.QueryRow(ctx, `
		INSERT INTO membership (space_id, user_id, role, role_id)
		SELECT $1, $2,
		       CASE WHEN r.name IN ('owner', 'admin', 'viewer') THEN r.name ELSE 'member' END,
		       r.id
		FROM role r
		WHERE r.id = $3 AND (r.space_id = $1 OR r.space_id IS NULL)
		RETURNING user_id, role, role_id, created_at`, spaceID, userID, roleID).
		Scan(&member.UserID, &member.Role, &member.RoleID, &member.CreatedAt)
	if err != nil {
		if errors.Is(mapErr(err), store.ErrNotFound) {
			return model.Member{}, store.ErrRoleNotFound
		}
		return model.Member{}, mapErr(err)
	}
	if err := p.pool.QueryRow(ctx, `SELECT email, display_name FROM "user" WHERE id = $1`, userID).
		Scan(&member.Email, &member.DisplayName); err != nil {
		return model.Member{}, mapErr(err)
	}
	roleRow, err := p.GetRole(ctx, spaceID, roleID)
	if err == nil {
		member.Permissions = roleRow.Permissions
	}
	return member, nil
}

func (p *Postgres) UpdateMemberRole(ctx context.Context, spaceID, userID, roleID uuid.UUID) (model.Member, error) {
	var member model.Member
	err := p.pool.QueryRow(ctx, `
		UPDATE membership m
		SET role = CASE WHEN r.name IN ('owner', 'admin', 'viewer') THEN r.name ELSE 'member' END,
		    role_id = r.id
		FROM role r
		WHERE m.space_id = $1 AND m.user_id = $2 AND r.id = $3
		  AND (r.space_id = $1 OR r.space_id IS NULL)
		RETURNING m.user_id, m.role, m.role_id, m.created_at`, spaceID, userID, roleID).
		Scan(&member.UserID, &member.Role, &member.RoleID, &member.CreatedAt)
	if err != nil {
		if errors.Is(mapErr(err), store.ErrNotFound) {
			return model.Member{}, store.ErrNotFound
		}
		return model.Member{}, mapErr(err)
	}
	if err := p.pool.QueryRow(ctx, `SELECT email, display_name FROM "user" WHERE id = $1`, userID).
		Scan(&member.Email, &member.DisplayName); err != nil {
		return model.Member{}, mapErr(err)
	}
	if roleRow, err := p.GetRole(ctx, spaceID, roleID); err == nil {
		member.Permissions = roleRow.Permissions
	}
	return member, nil
}

func (p *Postgres) RemoveMember(ctx context.Context, spaceID, userID uuid.UUID) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM membership WHERE space_id = $1 AND user_id = $2 AND role <> 'owner'`, spaceID, userID)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (p *Postgres) ListMembers(ctx context.Context, spaceID uuid.UUID) ([]model.Member, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT u.id, u.email, u.display_name, r.name, r.id, r.permissions, m.created_at
		FROM membership m
		JOIN "user" u ON u.id = m.user_id
		JOIN role r ON r.id = COALESCE(m.role_id, (SELECT id FROM role WHERE space_id IS NULL AND name = m.role))
		WHERE m.space_id = $1
		ORDER BY m.created_at`, spaceID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := []model.Member{}
	for rows.Next() {
		var m model.Member
		var perms []byte
		if err := rows.Scan(&m.UserID, &m.Email, &m.DisplayName, &m.Role, &m.RoleID, &perms, &m.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(perms, &m.Permissions)
		if m.Permissions == nil {
			m.Permissions = []string{}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

const invitationSelect = `
	SELECT i.id, i.space_id, i.email, i.role,
	       COALESCE(i.role_id, (SELECT id FROM role WHERE space_id IS NULL AND name = i.role)),
	       i.token_hash, i.invited_by,
	       COALESCE(u.display_name, ''), i.expires_at, i.accepted_at, i.revoked_at,
	       i.created_at, i.last_sent_at,
	       CASE
	           WHEN i.accepted_at IS NOT NULL THEN 'accepted'
	           WHEN i.revoked_at IS NOT NULL THEN 'revoked'
	           WHEN i.expires_at <= now() THEN 'expired'
	           ELSE 'pending'
	       END
	FROM invitation i
	JOIN "user" u ON u.id = i.invited_by`

func scanInvitation(row pgx.Row) (model.Invitation, error) {
	var inv model.Invitation
	err := row.Scan(&inv.ID, &inv.SpaceID, &inv.Email, &inv.Role, &inv.RoleID, &inv.TokenHash, &inv.InvitedBy,
		&inv.InvitedByName, &inv.ExpiresAt, &inv.AcceptedAt, &inv.RevokedAt,
		&inv.CreatedAt, &inv.LastSentAt, &inv.Status)
	return inv, mapErr(err)
}

func (p *Postgres) getInvitation(ctx context.Context, id uuid.UUID) (model.Invitation, error) {
	return scanInvitation(p.pool.QueryRow(ctx, invitationSelect+` WHERE i.id = $1`, id))
}

func (p *Postgres) CreateInvitation(ctx context.Context, inv model.Invitation) (model.Invitation, error) {
	if inv.ID == uuid.Nil {
		inv.ID = uuid.New()
	}
	if inv.RoleID == uuid.Nil {
		role, err := p.GetSystemRole(ctx, inv.Role)
		if err != nil {
			return model.Invitation{}, store.ErrRoleNotFound
		}
		inv.RoleID = role.ID
	}
	var id uuid.UUID
	err := p.pool.QueryRow(ctx, `
		INSERT INTO invitation (id, space_id, email, role, role_id, token_hash, invited_by, expires_at, last_sent_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now())
		RETURNING id`,
		inv.ID, inv.SpaceID, inv.Email, inv.Role, inv.RoleID, inv.TokenHash, inv.InvitedBy, inv.ExpiresAt).Scan(&id)
	if err != nil {
		if errors.Is(mapErr(err), store.ErrConflict) {
			return model.Invitation{}, store.ErrInvitationAlreadyExists
		}
		return model.Invitation{}, mapErr(err)
	}
	return p.getInvitation(ctx, id)
}

func (p *Postgres) ListInvitations(ctx context.Context, spaceID uuid.UUID) ([]model.Invitation, error) {
	rows, err := p.pool.Query(ctx, invitationSelect+`
		WHERE i.space_id = $1
		ORDER BY i.created_at DESC`, spaceID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := []model.Invitation{}
	for rows.Next() {
		inv, err := scanInvitation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

func (p *Postgres) GetInvitationByTokenHash(ctx context.Context, tokenHash string) (model.Invitation, error) {
	return scanInvitation(p.pool.QueryRow(ctx, invitationSelect+` WHERE i.token_hash = $1`, tokenHash))
}

func (p *Postgres) RevokeInvitation(ctx context.Context, spaceID, id uuid.UUID) (model.Invitation, error) {
	var updated uuid.UUID
	err := p.pool.QueryRow(ctx, `
		UPDATE invitation SET revoked_at = now()
		WHERE id = $1 AND space_id = $2 AND accepted_at IS NULL AND revoked_at IS NULL
		RETURNING id`, id, spaceID).Scan(&updated)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			var exists bool
			if qerr := p.pool.QueryRow(ctx, `SELECT true FROM invitation WHERE id = $1 AND space_id = $2`, id, spaceID).Scan(&exists); qerr != nil {
				return model.Invitation{}, mapErr(qerr)
			}
			return model.Invitation{}, store.ErrInvitationNotPending
		}
		return model.Invitation{}, mapErr(err)
	}
	return p.getInvitation(ctx, updated)
}

func (p *Postgres) ResendInvitation(ctx context.Context, spaceID, id uuid.UUID, tokenHash string, expiresAt time.Time) (model.Invitation, error) {
	var updated uuid.UUID
	err := p.pool.QueryRow(ctx, `
		UPDATE invitation
		SET token_hash = $3, expires_at = $4, last_sent_at = now()
		WHERE id = $1 AND space_id = $2 AND accepted_at IS NULL AND revoked_at IS NULL
		RETURNING id`, id, spaceID, tokenHash, expiresAt).Scan(&updated)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			var exists bool
			if qerr := p.pool.QueryRow(ctx, `SELECT true FROM invitation WHERE id = $1 AND space_id = $2`, id, spaceID).Scan(&exists); qerr != nil {
				return model.Invitation{}, mapErr(qerr)
			}
			return model.Invitation{}, store.ErrInvitationNotPending
		}
		return model.Invitation{}, mapErr(err)
	}
	return p.getInvitation(ctx, updated)
}

// lockInvitation 在事务内锁定邀请并做状态/邮箱校验。
func lockInvitation(ctx context.Context, tx pgx.Tx, tokenHash, email string) (model.Invitation, error) {
	var inv model.Invitation
	err := tx.QueryRow(ctx, `
		SELECT id, space_id, email, role,
		       COALESCE(role_id, (SELECT id FROM role WHERE space_id IS NULL AND name = invitation.role)),
		       token_hash, invited_by, expires_at, accepted_at, revoked_at, created_at, last_sent_at
		FROM invitation WHERE token_hash = $1 FOR UPDATE`, tokenHash).
		Scan(&inv.ID, &inv.SpaceID, &inv.Email, &inv.Role, &inv.RoleID, &inv.TokenHash, &inv.InvitedBy,
			&inv.ExpiresAt, &inv.AcceptedAt, &inv.RevokedAt, &inv.CreatedAt, &inv.LastSentAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return model.Invitation{}, store.ErrInvitationInvalid
		}
		return model.Invitation{}, mapErr(err)
	}
	switch {
	case inv.AcceptedAt != nil:
		return model.Invitation{}, store.ErrInvitationAccepted
	case inv.RevokedAt != nil:
		return model.Invitation{}, store.ErrInvitationRevoked
	case !inv.ExpiresAt.After(time.Now()):
		return model.Invitation{}, store.ErrInvitationExpired
	case !strings.EqualFold(inv.Email, strings.TrimSpace(email)):
		return model.Invitation{}, store.ErrInvitationEmailMismatch
	}
	return inv, nil
}

func insertTxAudit(ctx context.Context, tx pgx.Tx, e model.AuditEvent) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO audit_event (space_id, actor_id, action, resource_type, resource_id, result, request_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		e.SpaceID, e.ActorID, e.Action, e.ResourceType, e.ResourceID, e.Result, e.RequestID)
	return err
}

// addMemberTx 插入 membership 并返回成员视图；已是成员时返回 ErrInvitationAlreadyMember。
func addMemberTx(ctx context.Context, tx pgx.Tx, spaceID, userID, roleID uuid.UUID) (model.Member, model.User, error) {
	var user model.User
	err := tx.QueryRow(ctx, `
		SELECT id, email, password_hash, display_name, status, is_platform_admin, created_at, updated_at
		FROM "user" WHERE id = $1`, userID).
		Scan(&user.ID, &user.Email, &user.PasswordHash, &user.DisplayName, &user.Status, &user.IsPlatformAdmin, &user.CreatedAt, &user.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return model.Member{}, model.User{}, store.ErrInvitationUserUnavailable
		}
		return model.Member{}, model.User{}, mapErr(err)
	}
	var member model.Member
	err = tx.QueryRow(ctx, `
		INSERT INTO membership (space_id, user_id, role, role_id)
		SELECT $1, $2,
		       CASE WHEN r.name IN ('owner', 'admin', 'viewer') THEN r.name ELSE 'member' END,
		       r.id
		FROM role r
		WHERE r.id = $3 AND (r.space_id = $1 OR r.space_id IS NULL)
		RETURNING user_id, role, role_id, created_at`, spaceID, userID, roleID).
		Scan(&member.UserID, &member.Role, &member.RoleID, &member.CreatedAt)
	if err != nil {
		if errors.Is(mapErr(err), store.ErrConflict) {
			return model.Member{}, model.User{}, store.ErrInvitationAlreadyMember
		}
		if errors.Is(mapErr(err), store.ErrNotFound) {
			return model.Member{}, model.User{}, store.ErrRoleNotFound
		}
		return model.Member{}, model.User{}, mapErr(err)
	}
	member.Email = user.Email
	member.DisplayName = user.DisplayName
	return member, user, nil
}

func (p *Postgres) AcceptInvitation(ctx context.Context, in store.AcceptInvitationParams) (model.Invitation, model.Member, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return model.Invitation{}, model.Member{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	inv, err := lockInvitation(ctx, tx, in.TokenHash, in.Email)
	if err != nil {
		return model.Invitation{}, model.Member{}, err
	}
	member, _, err := addMemberTx(ctx, tx, inv.SpaceID, in.UserID, inv.RoleID)
	if err != nil {
		return model.Invitation{}, model.Member{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE invitation SET accepted_at = now() WHERE id = $1`, inv.ID); err != nil {
		return model.Invitation{}, model.Member{}, err
	}
	now := time.Now()
	inv.AcceptedAt = &now
	inv.Status = model.InvitationAccepted
	spaceID := inv.SpaceID
	actor := in.UserID
	events := []model.AuditEvent{
		{SpaceID: &spaceID, ActorID: &actor, Action: "invitation.accepted", ResourceType: "invitation", ResourceID: inv.ID.String(), Result: "SUCCESS", RequestID: in.RequestID},
		{SpaceID: &spaceID, ActorID: &actor, Action: "member.added", ResourceType: "membership", ResourceID: in.UserID.String(), Result: "SUCCESS", RequestID: in.RequestID},
	}
	for _, e := range events {
		if err := insertTxAudit(ctx, tx, e); err != nil {
			return model.Invitation{}, model.Member{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return model.Invitation{}, model.Member{}, err
	}
	return inv, member, nil
}

func (p *Postgres) RegisterWithInvitation(ctx context.Context, in store.RegisterWithInvitationParams) (model.User, model.Invitation, model.Member, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return model.User{}, model.Invitation{}, model.Member{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	inv, err := lockInvitation(ctx, tx, in.TokenHash, in.Email)
	if err != nil {
		return model.User{}, model.Invitation{}, model.Member{}, err
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT true FROM "user" WHERE email = $1`, strings.ToLower(strings.TrimSpace(in.Email))).Scan(&exists); err == nil {
		return model.User{}, model.Invitation{}, model.Member{}, store.ErrInvitationUserAlready
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return model.User{}, model.Invitation{}, model.Member{}, mapErr(err)
	}

	var user model.User
	err = tx.QueryRow(ctx, `
		INSERT INTO "user" (email, password_hash, display_name)
		VALUES ($1, $2, $3)
		RETURNING id, email, password_hash, display_name, status, is_platform_admin, created_at, updated_at`,
		strings.ToLower(strings.TrimSpace(in.Email)), in.PasswordHash, in.DisplayName).
		Scan(&user.ID, &user.Email, &user.PasswordHash, &user.DisplayName, &user.Status, &user.IsPlatformAdmin, &user.CreatedAt, &user.UpdatedAt)
	if err != nil {
		if errors.Is(mapErr(err), store.ErrConflict) {
			return model.User{}, model.Invitation{}, model.Member{}, store.ErrInvitationUserAlready
		}
		return model.User{}, model.Invitation{}, model.Member{}, mapErr(err)
	}
	member, _, err := addMemberTx(ctx, tx, inv.SpaceID, user.ID, inv.RoleID)
	if err != nil {
		return model.User{}, model.Invitation{}, model.Member{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE invitation SET accepted_at = now() WHERE id = $1`, inv.ID); err != nil {
		return model.User{}, model.Invitation{}, model.Member{}, err
	}
	now := time.Now()
	inv.AcceptedAt = &now
	inv.Status = model.InvitationAccepted
	spaceID := inv.SpaceID
	actor := user.ID
	events := []model.AuditEvent{
		{SpaceID: &spaceID, ActorID: &actor, Action: "invitation.accepted", ResourceType: "invitation", ResourceID: inv.ID.String(), Result: "SUCCESS", RequestID: in.RequestID},
		{SpaceID: &spaceID, ActorID: &actor, Action: "member.added", ResourceType: "membership", ResourceID: user.ID.String(), Result: "SUCCESS", RequestID: in.RequestID},
	}
	for _, e := range events {
		if err := insertTxAudit(ctx, tx, e); err != nil {
			return model.User{}, model.Invitation{}, model.Member{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return model.User{}, model.Invitation{}, model.Member{}, err
	}
	return user, inv, member, nil
}

func (p *Postgres) CreateCredential(ctx context.Context, c model.Credential) (model.Credential, error) {
	if c.AllowedUses == nil {
		c.AllowedUses = []string{}
	}
	var out model.Credential
	out.ID = c.ID
	err := p.pool.QueryRow(ctx, `
		INSERT INTO credential (id, space_id, owner_user_id, visibility, type, base_url, allowed_uses, payload_enc, fingerprint)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING space_id, owner_user_id, visibility, type, base_url, allowed_uses, fingerprint, revoked_at, created_at, updated_at`,
		c.ID, c.SpaceID, c.OwnerUserID, c.Visibility, c.Type, c.BaseURL, c.AllowedUses, c.PayloadEnc, c.Fingerprint).
		Scan(&out.SpaceID, &out.OwnerUserID, &out.Visibility, &out.Type, &out.BaseURL, &out.AllowedUses, &out.Fingerprint, &out.RevokedAt, &out.CreatedAt, &out.UpdatedAt)
	return out, mapErr(err)
}

func (p *Postgres) UpdateCredentialPayload(ctx context.Context, spaceID, credentialID uuid.UUID, payloadEnc string, fingerprint string) (model.Credential, error) {
	var out model.Credential
	err := p.pool.QueryRow(ctx, `
		UPDATE credential SET payload_enc=$3, fingerprint=$4, updated_at=now()
		WHERE space_id=$1 AND id=$2 AND revoked_at IS NULL
		RETURNING id, space_id, owner_user_id, visibility, type, base_url, allowed_uses, fingerprint, revoked_at, created_at, updated_at`,
		spaceID, credentialID, payloadEnc, fingerprint).
		Scan(&out.ID, &out.SpaceID, &out.OwnerUserID, &out.Visibility, &out.Type, &out.BaseURL, &out.AllowedUses, &out.Fingerprint, &out.RevokedAt, &out.CreatedAt, &out.UpdatedAt)
	return out, mapErr(err)
}

func (p *Postgres) RotateCredential(ctx context.Context, spaceID, credentialID uuid.UUID, payloadEnc, fingerprint, baseURL string) (model.Credential, error) {
	var out model.Credential
	err := p.pool.QueryRow(ctx, `
		UPDATE credential SET payload_enc=$3, fingerprint=$4, base_url=$5, updated_at=now()
		WHERE space_id=$1 AND id=$2 AND revoked_at IS NULL
		RETURNING id, space_id, owner_user_id, visibility, type, base_url, allowed_uses, fingerprint, revoked_at, created_at, updated_at`,
		spaceID, credentialID, payloadEnc, fingerprint, baseURL).
		Scan(&out.ID, &out.SpaceID, &out.OwnerUserID, &out.Visibility, &out.Type, &out.BaseURL, &out.AllowedUses, &out.Fingerprint, &out.RevokedAt, &out.CreatedAt, &out.UpdatedAt)
	return out, mapErr(err)
}

func (p *Postgres) ListCredentials(ctx context.Context, spaceID uuid.UUID) ([]model.Credential, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id, space_id, owner_user_id, visibility, type, base_url, allowed_uses, fingerprint, revoked_at, created_at, updated_at
		FROM credential WHERE space_id = $1 ORDER BY created_at DESC`, spaceID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := []model.Credential{}
	for rows.Next() {
		var c model.Credential
		if err := rows.Scan(&c.ID, &c.SpaceID, &c.OwnerUserID, &c.Visibility, &c.Type, &c.BaseURL, &c.AllowedUses, &c.Fingerprint, &c.RevokedAt, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (p *Postgres) GetCredential(ctx context.Context, spaceID, credentialID uuid.UUID) (model.Credential, error) {
	var c model.Credential
	err := p.pool.QueryRow(ctx, `
		SELECT id, space_id, owner_user_id, visibility, type, base_url, allowed_uses, payload_enc, fingerprint, revoked_at, created_at, updated_at
		FROM credential WHERE space_id = $1 AND id = $2 AND revoked_at IS NULL`, spaceID, credentialID).
		Scan(&c.ID, &c.SpaceID, &c.OwnerUserID, &c.Visibility, &c.Type, &c.BaseURL, &c.AllowedUses, &c.PayloadEnc, &c.Fingerprint, &c.RevokedAt, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return model.Credential{}, mapErr(err)
	}
	return c, nil
}

func (p *Postgres) RevokeCredential(ctx context.Context, spaceID, credentialID uuid.UUID) error {
	tag, err := p.pool.Exec(ctx, `
		UPDATE credential SET revoked_at = now(), updated_at = now()
		WHERE space_id = $1 AND id = $2 AND revoked_at IS NULL`, spaceID, credentialID)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return store.ErrNotFound
	}
	return nil
}

func scanTarget(row pgx.Row) (model.Target, error) {
	var t model.Target
	var quota []byte
	err := row.Scan(&t.ID, &t.SpaceID, &t.Name, &t.APIServer, &t.CredentialID, &t.Namespace,
		&t.IngressClass, &t.BaseDomain, &t.Status, &quota, &t.LastProbedAt, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return model.Target{}, mapErr(err)
	}
	t.QuotaSnapshot = quota
	return t, nil
}

const targetColumns = `id, space_id, name, api_server, credential_id, namespace, ingress_class, base_domain, status, quota_snapshot, last_probed_at, created_at, updated_at`

func (p *Postgres) CreateTarget(ctx context.Context, t model.Target) (model.Target, error) {
	if len(t.QuotaSnapshot) == 0 {
		t.QuotaSnapshot = json.RawMessage(`{}`)
	}
	row := p.pool.QueryRow(ctx, `
		INSERT INTO k3s_target (space_id, name, api_server, credential_id, namespace, ingress_class, base_domain, status, quota_snapshot)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING `+targetColumns,
		t.SpaceID, t.Name, t.APIServer, t.CredentialID, t.Namespace, t.IngressClass, t.BaseDomain, model.TargetUnverified, t.QuotaSnapshot)
	return scanTarget(row)
}

func (p *Postgres) CreateTargetWithCredential(ctx context.Context, t model.Target, c model.Credential) (model.Target, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return model.Target{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if c.AllowedUses == nil {
		c.AllowedUses = []string{}
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO credential (id, space_id, owner_user_id, visibility, type, base_url, allowed_uses, payload_enc, fingerprint)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		c.ID, c.SpaceID, c.OwnerUserID, c.Visibility, c.Type, c.BaseURL, c.AllowedUses, c.PayloadEnc, c.Fingerprint); err != nil {
		return model.Target{}, mapErr(err)
	}

	if len(t.QuotaSnapshot) == 0 {
		t.QuotaSnapshot = json.RawMessage(`{}`)
	}
	row := tx.QueryRow(ctx, `
		INSERT INTO k3s_target (space_id, name, api_server, credential_id, namespace, ingress_class, base_domain, status, quota_snapshot)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING `+targetColumns,
		t.SpaceID, t.Name, t.APIServer, c.ID, t.Namespace, t.IngressClass, t.BaseDomain, model.TargetUnverified, t.QuotaSnapshot)
	out, err := scanTarget(row)
	if err != nil {
		return model.Target{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return model.Target{}, err
	}
	return out, nil
}

func (p *Postgres) ListTargets(ctx context.Context, spaceID uuid.UUID) ([]model.Target, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+targetColumns+` FROM k3s_target WHERE space_id = $1 ORDER BY created_at`, spaceID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := []model.Target{}
	for rows.Next() {
		t, err := scanTarget(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (p *Postgres) GetTarget(ctx context.Context, spaceID, targetID uuid.UUID) (model.Target, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+targetColumns+` FROM k3s_target WHERE space_id = $1 AND id = $2`, spaceID, targetID)
	return scanTarget(row)
}

func (p *Postgres) UpdateTargetProbe(ctx context.Context, spaceID, targetID uuid.UUID, status string, quota json.RawMessage, probedAt time.Time) (model.Target, error) {
	if len(quota) == 0 {
		quota = json.RawMessage(`{}`)
	}
	row := p.pool.QueryRow(ctx, `
		UPDATE k3s_target
		SET status = $3, quota_snapshot = $4, last_probed_at = $5
		WHERE space_id = $1 AND id = $2
		RETURNING `+targetColumns, spaceID, targetID, status, quota, probedAt)
	return scanTarget(row)
}

// DeleteTarget 删除未被部署计划或部署记录引用的 target。
func (p *Postgres) DeleteTarget(ctx context.Context, spaceID, targetID uuid.UUID) error {
	tag, err := p.pool.Exec(ctx, `
		DELETE FROM k3s_target t
		WHERE t.space_id = $1 AND t.id = $2
		  AND NOT EXISTS (SELECT 1 FROM project_environment e WHERE e.target_id = t.id)
		  AND NOT EXISTS (SELECT 1 FROM deploy_plan dp WHERE dp.target_id = t.id)
		  AND NOT EXISTS (SELECT 1 FROM deployment d WHERE d.target_id = t.id)`, spaceID, targetID)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	var exists bool
	if err := p.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM k3s_target WHERE space_id = $1 AND id = $2)`, spaceID, targetID).Scan(&exists); err != nil {
		return mapErr(err)
	}
	if exists {
		return store.ErrConflict
	}
	return store.ErrNotFound
}

func (p *Postgres) InsertAuditEvent(ctx context.Context, e model.AuditEvent) error {
	actorType := e.ActorType
	if actorType == "" {
		actorType = "user"
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO audit_event (space_id, actor_id, actor_type, token_id, token_name, operation_id, idempotency_key, replayed,
			action, resource_type, resource_id, result, request_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		e.SpaceID, e.ActorID, actorType, e.TokenID, e.TokenName, e.OperationID, e.IdempotencyKey, e.Replayed,
		e.Action, e.ResourceType, e.ResourceID, e.Result, e.RequestID)
	return mapErr(err)
}

const auditEventColumns = `id, space_id, actor_id, actor_type, token_id, token_name, operation_id, idempotency_key, replayed,
	action, resource_type, resource_id, result, request_id, created_at`

func scanAuditEvent(row pgx.Row) (model.AuditEvent, error) {
	var e model.AuditEvent
	err := row.Scan(&e.ID, &e.SpaceID, &e.ActorID, &e.ActorType, &e.TokenID, &e.TokenName, &e.OperationID, &e.IdempotencyKey, &e.Replayed,
		&e.Action, &e.ResourceType, &e.ResourceID, &e.Result, &e.RequestID, &e.CreatedAt)
	return e, err
}

func (p *Postgres) ListAuditEvents(ctx context.Context, spaceID uuid.UUID, limit int) ([]model.AuditEvent, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT `+auditEventColumns+`
		FROM audit_event WHERE space_id = $1 ORDER BY created_at DESC LIMIT $2`, spaceID, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := []model.AuditEvent{}
	for rows.Next() {
		e, err := scanAuditEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (p *Postgres) ListAuditEventsForExport(ctx context.Context, spaceID uuid.UUID, from, to time.Time, limit int) ([]model.AuditEvent, error) {
	if limit <= 0 || limit > 50000 {
		limit = 10000
	}
	rows, err := p.pool.Query(ctx, `
		SELECT `+auditEventColumns+`
		FROM audit_event
		WHERE space_id = $1 AND created_at >= $2 AND created_at < $3
		ORDER BY created_at ASC, id ASC
		LIMIT $4`, spaceID, from, to, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	out := []model.AuditEvent{}
	for rows.Next() {
		e, err := scanAuditEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (p *Postgres) CountAuditEventsBefore(ctx context.Context, before time.Time) (int64, error) {
	var n int64
	err := p.pool.QueryRow(ctx, `SELECT count(*) FROM audit_event WHERE created_at < $1`, before).Scan(&n)
	return n, mapErr(err)
}

func (p *Postgres) CountBuildLogsBefore(ctx context.Context, before time.Time) (int64, error) {
	var n int64
	err := p.pool.QueryRow(ctx, `SELECT count(*) FROM build_log WHERE created_at < $1`, before).Scan(&n)
	return n, mapErr(err)
}

// PurgeAuditEventsBefore 删除早于 before 的审计事件，并在同一事务内写入 summary 生成的留痕事件。
// audit_event 的 append-only 触发器只对本维护事务临时关闭；删除或留痕任一失败都会回滚，
// 因此不会出现“已删除但没有审计记录”的静默清理。
func (p *Postgres) PurgeAuditEventsBefore(ctx context.Context, before time.Time, summary func(store.PurgeStats) model.AuditEvent) (store.PurgeStats, error) {
	if summary == nil {
		return store.PurgeStats{}, fmt.Errorf("审计清理必须提供留痕事件")
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return store.PurgeStats{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('fast_cicd_retention'))`); err != nil {
		return store.PurgeStats{}, err
	}
	var stats store.PurgeStats
	if err := tx.QueryRow(ctx, `
		SELECT count(*), COALESCE(min(created_at), 'epoch'::timestamptz), COALESCE(max(created_at), 'epoch'::timestamptz)
		FROM audit_event WHERE created_at < $1`, before).Scan(&stats.Deleted, &stats.Oldest, &stats.Newest); err != nil {
		return store.PurgeStats{}, mapErr(err)
	}
	if stats.Deleted == 0 {
		stats.Oldest = time.Time{}
		stats.Newest = time.Time{}
		return stats, tx.Commit(ctx)
	}

	if _, err := tx.Exec(ctx, `ALTER TABLE audit_event DISABLE TRIGGER trg_audit_event_immutable`); err != nil {
		return store.PurgeStats{}, fmt.Errorf("临时关闭审计触发器失败: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM audit_event WHERE created_at < $1`, before); err != nil {
		return store.PurgeStats{}, mapErr(err)
	}
	if _, err := tx.Exec(ctx, `ALTER TABLE audit_event ENABLE TRIGGER trg_audit_event_immutable`); err != nil {
		return store.PurgeStats{}, fmt.Errorf("恢复审计触发器失败: %w", err)
	}
	event := summary(stats)
	if _, err := tx.Exec(ctx, `
		INSERT INTO audit_event (space_id, actor_id, action, resource_type, resource_id, result, request_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		event.SpaceID, event.ActorID, event.Action, event.ResourceType, event.ResourceID, event.Result, event.RequestID); err != nil {
		return store.PurgeStats{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return store.PurgeStats{}, err
	}
	return stats, nil
}

// PurgeBuildLogsBefore 删除早于 before 的构建日志行，返回时间范围与实际删除数。
func (p *Postgres) PurgeBuildLogsBefore(ctx context.Context, before time.Time) (store.PurgeStats, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return store.PurgeStats{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('fast_cicd_retention'))`); err != nil {
		return store.PurgeStats{}, err
	}
	var stats store.PurgeStats
	if err := tx.QueryRow(ctx, `
		SELECT count(*), COALESCE(min(created_at), 'epoch'::timestamptz), COALESCE(max(created_at), 'epoch'::timestamptz)
		FROM build_log WHERE created_at < $1`, before).Scan(&stats.Deleted, &stats.Oldest, &stats.Newest); err != nil {
		return store.PurgeStats{}, mapErr(err)
	}
	if stats.Deleted == 0 {
		stats.Oldest = time.Time{}
		stats.Newest = time.Time{}
		return stats, tx.Commit(ctx)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM build_log WHERE created_at < $1`, before); err != nil {
		return store.PurgeStats{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return store.PurgeStats{}, err
	}
	return stats, nil
}

func (p *Postgres) CountApprovalRequestsBefore(ctx context.Context, before time.Time) (int64, error) {
	var n int64
	err := p.pool.QueryRow(ctx, `
		SELECT count(*) FROM environment_approval
		WHERE status <> 'PENDING' AND COALESCE(decided_at, updated_at) < $1`, before).Scan(&n)
	return n, mapErr(err)
}

func (p *Postgres) CountAutoDeployAttemptsBefore(ctx context.Context, before time.Time) (int64, error) {
	var n int64
	err := p.pool.QueryRow(ctx, `SELECT count(*) FROM auto_deploy_attempt WHERE created_at < $1`, before).Scan(&n)
	return n, mapErr(err)
}

// PurgeApprovalRequestsBefore 删除早于 before 的已结束审批请求；PENDING 无论多久都保留。
func (p *Postgres) PurgeApprovalRequestsBefore(ctx context.Context, before time.Time) (store.PurgeStats, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return store.PurgeStats{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('fast_cicd_retention'))`); err != nil {
		return store.PurgeStats{}, err
	}
	var stats store.PurgeStats
	if err := tx.QueryRow(ctx, `
		SELECT count(*), COALESCE(min(COALESCE(decided_at, updated_at)), 'epoch'::timestamptz),
		       COALESCE(max(COALESCE(decided_at, updated_at)), 'epoch'::timestamptz)
		FROM environment_approval
		WHERE status <> 'PENDING' AND COALESCE(decided_at, updated_at) < $1`, before).
		Scan(&stats.Deleted, &stats.Oldest, &stats.Newest); err != nil {
		return store.PurgeStats{}, mapErr(err)
	}
	if stats.Deleted == 0 {
		stats.Oldest = time.Time{}
		stats.Newest = time.Time{}
		return stats, tx.Commit(ctx)
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM environment_approval
		WHERE status <> 'PENDING' AND COALESCE(decided_at, updated_at) < $1`, before); err != nil {
		return store.PurgeStats{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return store.PurgeStats{}, err
	}
	return stats, nil
}

// PurgeAutoDeployAttemptsBefore 删除早于 before 的自动发布尝试记录。
func (p *Postgres) PurgeAutoDeployAttemptsBefore(ctx context.Context, before time.Time) (store.PurgeStats, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return store.PurgeStats{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('fast_cicd_retention'))`); err != nil {
		return store.PurgeStats{}, err
	}
	var stats store.PurgeStats
	if err := tx.QueryRow(ctx, `
		SELECT count(*), COALESCE(min(created_at), 'epoch'::timestamptz), COALESCE(max(created_at), 'epoch'::timestamptz)
		FROM auto_deploy_attempt WHERE created_at < $1`, before).
		Scan(&stats.Deleted, &stats.Oldest, &stats.Newest); err != nil {
		return store.PurgeStats{}, mapErr(err)
	}
	if stats.Deleted == 0 {
		stats.Oldest = time.Time{}
		stats.Newest = time.Time{}
		return stats, tx.Commit(ctx)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM auto_deploy_attempt WHERE created_at < $1`, before); err != nil {
		return store.PurgeStats{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return store.PurgeStats{}, err
	}
	return stats, nil
}

// IncrementRateLimitBucket 固定窗口原子计数；返回当前窗口内的新计数。
// 过期窗口在同一条 UPSERT 内重置，多副本依赖行锁串行化。
func (p *Postgres) IncrementRateLimitBucket(ctx context.Context, key string, window time.Duration, now time.Time) (int, error) {
	var count int
	err := p.pool.QueryRow(ctx, `
		INSERT INTO rate_limit_bucket (key, window_start, count, updated_at)
		VALUES ($1, $2, 1, $2)
		ON CONFLICT (key) DO UPDATE SET
			count = CASE WHEN rate_limit_bucket.window_start <= $3 THEN 1 ELSE rate_limit_bucket.count + 1 END,
			window_start = CASE WHEN rate_limit_bucket.window_start <= $3 THEN $2 ELSE rate_limit_bucket.window_start END,
			updated_at = $2
		RETURNING count`, key, now, now.Add(-window)).Scan(&count)
	return count, mapErr(err)
}

// LoginLockRemaining 返回给定维度中最长的剩余登录锁定时间。
func (p *Postgres) LoginLockRemaining(ctx context.Context, keys []string, now time.Time) (time.Duration, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	var lockedUntil time.Time
	err := p.pool.QueryRow(ctx, `
		SELECT COALESCE(max(locked_until), 'epoch'::timestamptz)
		FROM login_attempt
		WHERE key = ANY($1) AND locked_until > $2`, keys, now).Scan(&lockedUntil)
	if err != nil {
		return 0, mapErr(err)
	}
	if !lockedUntil.After(now) {
		return 0, nil
	}
	return lockedUntil.Sub(now), nil
}

// RecordLoginFailures 对 IP/邮箱维度原子累加失败次数；达到阈值时写入锁定期限。
func (p *Postgres) RecordLoginFailures(ctx context.Context, keys []string, maxFailures int, window, lockout time.Duration, now time.Time) (bool, time.Duration, error) {
	if maxFailures < 1 {
		maxFailures = 1
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	justLocked := false
	var lockFor time.Duration
	for _, key := range keys {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "login:"+key); err != nil {
			return false, 0, mapErr(err)
		}
		var windowStart time.Time
		var failures int
		var lockedUntil *time.Time
		err := tx.QueryRow(ctx, `
			SELECT window_start, failures, locked_until FROM login_attempt WHERE key=$1`, key).
			Scan(&windowStart, &failures, &lockedUntil)
		if errors.Is(err, pgx.ErrNoRows) {
			windowStart = now
			failures = 1
			lockedUntil = nil
			if failures >= maxFailures {
				until := now.Add(lockout)
				lockedUntil = &until
				failures = 0
				justLocked = true
				if lockout > lockFor {
					lockFor = lockout
				}
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO login_attempt (key, window_start, failures, locked_until, updated_at)
				VALUES ($1,$2,$3,$4,$5)`, key, windowStart, failures, lockedUntil, now); err != nil {
				return false, 0, mapErr(err)
			}
			continue
		}
		if err != nil {
			return false, 0, mapErr(err)
		}
		if lockedUntil != nil && lockedUntil.After(now) {
			if wait := lockedUntil.Sub(now); wait > lockFor {
				lockFor = wait
			}
			continue
		}
		lockedUntil = nil
		if windowStart.IsZero() || now.Sub(windowStart) >= window {
			windowStart = now
			failures = 0
		}
		failures++
		if failures >= maxFailures {
			until := now.Add(lockout)
			lockedUntil = &until
			failures = 0
			windowStart = now
			justLocked = true
			if lockout > lockFor {
				lockFor = lockout
			}
		}
		if _, err := tx.Exec(ctx, `
			UPDATE login_attempt
			SET window_start=$2, failures=$3, locked_until=$4, updated_at=$5
			WHERE key=$1`, key, windowStart, failures, lockedUntil, now); err != nil {
			return false, 0, mapErr(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, 0, err
	}
	return justLocked, lockFor, nil
}

// ResetLoginAttempts 清除登录成功/禁用账号的分失败计数与锁定。
func (p *Postgres) ResetLoginAttempts(ctx context.Context, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	_, err := p.pool.Exec(ctx, `DELETE FROM login_attempt WHERE key = ANY($1)`, keys)
	return mapErr(err)
}

// PruneRateLimitState 清理早于 before 的限流/登录失败状态，避免 key 长期累积。
func (p *Postgres) PruneRateLimitState(ctx context.Context, before time.Time) error {
	if _, err := p.pool.Exec(ctx, `DELETE FROM rate_limit_bucket WHERE updated_at < $1`, before); err != nil {
		return mapErr(err)
	}
	if _, err := p.pool.Exec(ctx, `DELETE FROM login_attempt WHERE updated_at < $1`, before); err != nil {
		return mapErr(err)
	}
	return nil
}

func (p *Postgres) ListSystemSettings(ctx context.Context) ([]model.SystemSetting, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT key, value, is_secret, updated_by, updated_at, version
		FROM system_setting ORDER BY key`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.SystemSetting{}
	for rows.Next() {
		var s model.SystemSetting
		if err := rows.Scan(&s.Key, &s.Value, &s.IsSecret, &s.UpdatedBy, &s.UpdatedAt, &s.Version); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (p *Postgres) UpsertSystemSetting(ctx context.Context, s model.SystemSetting) (model.SystemSetting, error) {
	var out model.SystemSetting
	err := p.pool.QueryRow(ctx, `
		INSERT INTO system_setting (key, value, is_secret, updated_by)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (key) DO UPDATE
		SET value = EXCLUDED.value,
		    is_secret = EXCLUDED.is_secret,
		    updated_by = EXCLUDED.updated_by,
		    updated_at = now(),
		    version = system_setting.version + 1
		RETURNING key, value, is_secret, updated_by, updated_at, version`,
		s.Key, s.Value, s.IsSecret, s.UpdatedBy).
		Scan(&out.Key, &out.Value, &out.IsSecret, &out.UpdatedBy, &out.UpdatedAt, &out.Version)
	return out, mapErr(err)
}

func (p *Postgres) InsertStateTransition(ctx context.Context, t model.StateTransition) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO state_transition (space_id, resource_type, resource_id, from_state, to_state, actor_id)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		t.SpaceID, t.ResourceType, t.ResourceID, t.FromState, t.ToState, t.ActorID)
	return mapErr(err)
}

func (p *Postgres) ListStateTransitions(ctx context.Context, resourceType string, resourceID uuid.UUID) ([]model.StateTransition, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id, space_id, resource_type, resource_id, from_state, to_state, actor_id, created_at
		FROM state_transition WHERE resource_type = $1 AND resource_id = $2
		ORDER BY created_at`, resourceType, resourceID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.StateTransition{}
	for rows.Next() {
		var t model.StateTransition
		if err := rows.Scan(&t.ID, &t.SpaceID, &t.ResourceType, &t.ResourceID, &t.FromState, &t.ToState, &t.ActorID, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

const projectColumns = `id, space_id, name, app_name, source_kind, repo_ref, dockerfile_path, target_id,
	source_credential_id, registry_credential_id, image_repository, build_timeout_seconds,
	max_concurrent_builds, auto_deploy_enabled, auto_deploy_refs, webhook_enabled, webhook_refs, webhook_secret_enc,
	webhook_last_triggered_at, webhook_last_build_id, preview_enabled, preview_ttl_minutes,
	preview_env, preview_replicas, preview_cpu_request, preview_cpu_limit,
	preview_memory_request, preview_memory_limit, pr_gate_enabled, pr_gate_required_approvals,
	status, created_at, updated_at,
	deploy_window_enabled, deploy_window_start, deploy_window_end, deploy_window_days, deploy_window_tz, deploy_window_last_run`

func scanProject(row pgx.Row) (model.Project, error) {
	var p model.Project
	err := row.Scan(&p.ID, &p.SpaceID, &p.Name, &p.AppName, &p.SourceKind, &p.RepoRef, &p.DockerfilePath,
		&p.TargetID, &p.SourceCredentialID, &p.RegistryCredentialID, &p.ImageRepository,
		&p.BuildTimeoutSeconds, &p.MaxConcurrentBuilds, &p.AutoDeployEnabled, &p.AutoDeployRefs,
		&p.WebhookEnabled, &p.WebhookRefs, &p.WebhookSecretEnc, &p.WebhookLastTriggeredAt, &p.WebhookLastBuildID,
		&p.PreviewEnabled, &p.PreviewTTLMinutes,
		&p.PreviewEnv, &p.PreviewReplicas, &p.PreviewCPURequest, &p.PreviewCPULimit,
		&p.PreviewMemoryRequest, &p.PreviewMemoryLimit, &p.PRGateEnabled, &p.PRGateRequiredApprovals,
		&p.Status, &p.CreatedAt, &p.UpdatedAt,
		&p.DeployWindowEnabled, &p.DeployWindowStart, &p.DeployWindowEnd, &p.DeployWindowDays, &p.DeployWindowTZ, &p.DeployWindowLastRun)
	return p, mapErr(err)
}

func (p *Postgres) CreateProject(ctx context.Context, project model.Project, sc model.SourceConnection) (model.Project, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return model.Project{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	row := tx.QueryRow(ctx, `
		INSERT INTO project (id, space_id, name, app_name, source_kind, repo_ref, dockerfile_path, target_id,
			source_credential_id, registry_credential_id, image_repository, status)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		RETURNING `+projectColumns,
		project.ID, project.SpaceID, project.Name, project.AppName, project.SourceKind, project.RepoRef,
		project.DockerfilePath, project.TargetID, project.SourceCredentialID,
		project.RegistryCredentialID, project.ImageRepository, project.Status)
	created, err := scanProject(row)
	if err != nil {
		return model.Project{}, err
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO source_connection (project_id, kind, endpoint, path, default_branch)
		VALUES ($1,$2,$3,$4,$5)`,
		project.ID, sc.Kind, sc.Endpoint, sc.Path, sc.DefaultBranch); err != nil {
		return model.Project{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return model.Project{}, err
	}
	return created, nil
}

func (p *Postgres) GetProject(ctx context.Context, spaceID, projectID uuid.UUID) (model.Project, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+projectColumns+` FROM project WHERE space_id=$1 AND id=$2`, spaceID, projectID)
	return scanProject(row)
}

func (p *Postgres) ListProjects(ctx context.Context, spaceID uuid.UUID) ([]model.Project, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+projectColumns+` FROM project WHERE space_id=$1 ORDER BY created_at DESC`, spaceID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.Project{}
	for rows.Next() {
		project, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, project)
	}
	return out, rows.Err()
}

func (p *Postgres) UpdateProjectValidated(ctx context.Context, projectID uuid.UUID, status string, validatedAt time.Time) (model.Project, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE project SET status=$2, updated_at=now() WHERE id=$1 RETURNING `+projectColumns, projectID, status)
	project, err := scanProject(row)
	if err != nil {
		return model.Project{}, err
	}
	if _, err := p.pool.Exec(ctx, `
		UPDATE source_connection SET last_validated_at=$2, updated_at=now() WHERE project_id=$1`, projectID, validatedAt); err != nil {
		return model.Project{}, mapErr(err)
	}
	return project, nil
}

func (p *Postgres) UpdateProjectConfig(ctx context.Context, spaceID, projectID uuid.UUID, name, dockerfilePath, imageRepo string, targetID, registryCredentialID *uuid.UUID, buildTimeoutSeconds *int, maxConcurrentBuilds int, autoDeployEnabled bool, autoDeployRefs []string, defaultBranch string, status string, validatedAt *time.Time, window model.ProjectDeployWindow) (model.Project, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return model.Project{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	row := tx.QueryRow(ctx, `
		UPDATE project SET name=$3, dockerfile_path=$4, image_repository=$5, target_id=$6,
			registry_credential_id=$7, build_timeout_seconds=$8, max_concurrent_builds=$9,
			auto_deploy_enabled=$10, auto_deploy_refs=$11, status=$12, updated_at=now(),
			deploy_window_enabled=$13, deploy_window_start=$14, deploy_window_end=$15,
			deploy_window_days=$16, deploy_window_tz=$17
		WHERE space_id=$1 AND id=$2
		RETURNING `+projectColumns,
		spaceID, projectID, name, dockerfilePath, imageRepo, targetID, registryCredentialID, buildTimeoutSeconds,
		maxConcurrentBuilds, autoDeployEnabled, autoDeployRefs, status,
		window.Enabled, window.Start, window.End, window.Days, window.TZ)
	project, err := scanProject(row)
	if err != nil {
		return model.Project{}, err
	}
	if targetID == nil {
		if _, err := tx.Exec(ctx, `DELETE FROM project_environment WHERE space_id=$1 AND project_id=$2`, spaceID, projectID); err != nil {
			return model.Project{}, mapErr(err)
		}
	} else {
		if _, err := tx.Exec(ctx, `
			UPDATE project_environment SET target_id=$3, updated_at=now()
			WHERE space_id=$1 AND project_id=$2
			  AND position = (SELECT MIN(position) FROM project_environment WHERE project_id=$2)`,
			spaceID, projectID, *targetID); err != nil {
			return model.Project{}, mapErr(err)
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE source_connection SET default_branch=$2, last_validated_at=$3, updated_at=now() WHERE project_id=$1`,
		projectID, defaultBranch, validatedAt); err != nil {
		return model.Project{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return model.Project{}, err
	}
	return project, nil
}

// ListDeployWindowProjects 返回所有启用定时发布窗口的项目，供调度器跨空间扫描。
func (p *Postgres) ListDeployWindowProjects(ctx context.Context) ([]model.Project, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+projectColumns+` FROM project WHERE deploy_window_enabled ORDER BY created_at ASC`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.Project{}
	for rows.Next() {
		project, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, project)
	}
	return out, rows.Err()
}

// ClaimDeployWindowRun 原子抢占窗口触发权：last_run 为空或早于窗口开始才更新成功。
// 多副本同时扫描时只有一个副本能 claim 到，避免同一窗口重复发布。
func (p *Postgres) ClaimDeployWindowRun(ctx context.Context, projectID uuid.UUID, windowStart time.Time) (bool, error) {
	tag, err := p.pool.Exec(ctx, `
		UPDATE project SET deploy_window_last_run = now(), updated_at = now()
		WHERE id=$1 AND (deploy_window_last_run IS NULL OR deploy_window_last_run < $2)`,
		projectID, windowStart)
	if err != nil {
		return false, mapErr(err)
	}
	return tag.RowsAffected() == 1, nil
}

func (p *Postgres) GetSourceConnection(ctx context.Context, projectID uuid.UUID) (model.SourceConnection, error) {
	var sc model.SourceConnection
	err := p.pool.QueryRow(ctx, `
		SELECT id, project_id, kind, endpoint, path, default_branch, last_validated_at, created_at, updated_at
		FROM source_connection WHERE project_id=$1 ORDER BY created_at LIMIT 1`, projectID).
		Scan(&sc.ID, &sc.ProjectID, &sc.Kind, &sc.Endpoint, &sc.Path, &sc.DefaultBranch, &sc.LastValidatedAt, &sc.CreatedAt, &sc.UpdatedAt)
	return sc, mapErr(err)
}

// ListProjectEnvironments 返回项目环境列表（按晋级顺序）。
func (p *Postgres) ListProjectEnvironments(ctx context.Context, spaceID, projectID uuid.UUID) ([]model.ProjectEnvironment, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id, space_id, project_id, name, target_id, position, auto_promote,
			approval_required, approval_count, approval_ttl_minutes, created_at, updated_at
		FROM project_environment
		WHERE space_id=$1 AND project_id=$2
		ORDER BY position ASC`, spaceID, projectID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.ProjectEnvironment{}
	for rows.Next() {
		var env model.ProjectEnvironment
		if err := rows.Scan(&env.ID, &env.SpaceID, &env.ProjectID, &env.Name, &env.TargetID,
			&env.Position, &env.AutoPromote, &env.ApprovalRequired, &env.ApprovalCount, &env.ApprovalTTLMinutes,
			&env.CreatedAt, &env.UpdatedAt); err != nil {
			return nil, err
		}
		if env.ApprovalCount < 1 {
			env.ApprovalCount = 1
		}
		if env.ApprovalTTLMinutes < 1 {
			env.ApprovalTTLMinutes = 1440
		}
		out = append(out, env)
	}
	return out, rows.Err()
}

const autoDeployRuleColumns = `id, space_id, project_id, name, ref_kind, match_mode, pattern, environment,
	priority, enabled, created_at, updated_at`

func scanAutoDeployRule(row pgx.Row) (model.AutoDeployRule, error) {
	var rule model.AutoDeployRule
	err := row.Scan(&rule.ID, &rule.SpaceID, &rule.ProjectID, &rule.Name, &rule.RefKind, &rule.MatchMode,
		&rule.Pattern, &rule.Environment, &rule.Priority, &rule.Enabled, &rule.CreatedAt, &rule.UpdatedAt)
	return rule, mapErr(err)
}

func (p *Postgres) ListAutoDeployRules(ctx context.Context, spaceID, projectID uuid.UUID) ([]model.AutoDeployRule, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+autoDeployRuleColumns+`
		FROM project_auto_deploy_rule
		WHERE space_id=$1 AND project_id=$2
		ORDER BY priority ASC, created_at ASC, id ASC`, spaceID, projectID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.AutoDeployRule{}
	for rows.Next() {
		rule, err := scanAutoDeployRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rule)
	}
	return out, rows.Err()
}

func (p *Postgres) CreateAutoDeployRule(ctx context.Context, rule model.AutoDeployRule) (model.AutoDeployRule, error) {
	if rule.ID == uuid.Nil {
		rule.ID = uuid.New()
	}
	row := p.pool.QueryRow(ctx, `
		INSERT INTO project_auto_deploy_rule (id, space_id, project_id, name, ref_kind, match_mode, pattern, environment, priority, enabled)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		RETURNING `+autoDeployRuleColumns,
		rule.ID, rule.SpaceID, rule.ProjectID, rule.Name, rule.RefKind, rule.MatchMode, rule.Pattern, rule.Environment, rule.Priority, rule.Enabled)
	return scanAutoDeployRule(row)
}

func (p *Postgres) UpdateAutoDeployRule(ctx context.Context, rule model.AutoDeployRule) (model.AutoDeployRule, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE project_auto_deploy_rule
		SET name=$4, ref_kind=$5, match_mode=$6, pattern=$7, environment=$8, priority=$9, enabled=$10, updated_at=now()
		WHERE id=$1 AND space_id=$2 AND project_id=$3
		RETURNING `+autoDeployRuleColumns,
		rule.ID, rule.SpaceID, rule.ProjectID, rule.Name, rule.RefKind, rule.MatchMode, rule.Pattern, rule.Environment, rule.Priority, rule.Enabled)
	return scanAutoDeployRule(row)
}

func (p *Postgres) DeleteAutoDeployRule(ctx context.Context, spaceID, projectID, ruleID uuid.UUID) error {
	tag, err := p.pool.Exec(ctx, `
		DELETE FROM project_auto_deploy_rule
		WHERE id=$1 AND space_id=$2 AND project_id=$3`, ruleID, spaceID, projectID)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return store.ErrNotFound
	}
	return nil
}

// ReplaceProjectEnvironments 整体替换项目环境列表，并把首个环境的 target 同步为项目默认 target。
func (p *Postgres) ReplaceProjectEnvironments(ctx context.Context, spaceID, projectID uuid.UUID, envs []model.ProjectEnvironment) (model.Project, []model.ProjectEnvironment, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return model.Project{}, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var exists int
	if err := tx.QueryRow(ctx, `SELECT 1 FROM project WHERE space_id=$1 AND id=$2 FOR UPDATE`, spaceID, projectID).Scan(&exists); err != nil {
		return model.Project{}, nil, mapErr(err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM project_environment WHERE space_id=$1 AND project_id=$2`, spaceID, projectID); err != nil {
		return model.Project{}, nil, mapErr(err)
	}
	out := make([]model.ProjectEnvironment, 0, len(envs))
	for i, env := range envs {
		id := env.ID
		if id == uuid.Nil {
			id = uuid.New()
		}
		if env.ApprovalCount < 1 {
			env.ApprovalCount = 1
		}
		if env.ApprovalTTLMinutes < 5 {
			env.ApprovalTTLMinutes = 1440
		}
		var saved model.ProjectEnvironment
		if err := tx.QueryRow(ctx, `
			INSERT INTO project_environment (id, space_id, project_id, name, target_id, position, auto_promote,
				approval_required, approval_count, approval_ttl_minutes)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
			RETURNING id, space_id, project_id, name, target_id, position, auto_promote,
				approval_required, approval_count, approval_ttl_minutes, created_at, updated_at`,
			id, spaceID, projectID, env.Name, env.TargetID, i, env.AutoPromote,
			env.ApprovalRequired, env.ApprovalCount, env.ApprovalTTLMinutes).
			Scan(&saved.ID, &saved.SpaceID, &saved.ProjectID, &saved.Name, &saved.TargetID,
				&saved.Position, &saved.AutoPromote, &saved.ApprovalRequired, &saved.ApprovalCount,
				&saved.ApprovalTTLMinutes, &saved.CreatedAt, &saved.UpdatedAt); err != nil {
			return model.Project{}, nil, mapErr(err)
		}
		out = append(out, saved)
	}
	var targetID *uuid.UUID
	if len(out) > 0 {
		v := out[0].TargetID
		targetID = &v
	}
	row := tx.QueryRow(ctx, `
		UPDATE project SET target_id=$3, updated_at=now()
		WHERE space_id=$1 AND id=$2
		RETURNING `+projectColumns, spaceID, projectID, targetID)
	project, err := scanProject(row)
	if err != nil {
		return model.Project{}, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return model.Project{}, nil, err
	}
	return project, out, nil
}

// ---------- 环境审批 ----------

const approvalColumns = `id, space_id, project_id, source_deployment_id, from_environment,
	target_environment, target_id, spec_id, image_digest, required_approvals, status, requested_by, requested_by_token_id,
	decision_note, deployment_id, execution_error, decided_at, expires_at,
	last_reminded_at, reminder_count, expiry_reminded_at, created_at, updated_at`

func scanApproval(row pgx.Row) (model.PromotionApproval, error) {
	var a model.PromotionApproval
	err := row.Scan(&a.ID, &a.SpaceID, &a.ProjectID, &a.SourceDeploymentID, &a.FromEnvironment,
		&a.TargetEnvironment, &a.TargetID, &a.SpecID, &a.ImageDigest, &a.RequiredApprovals, &a.Status,
		&a.RequestedBy, &a.RequestedByTokenID, &a.DecisionNote, &a.DeploymentID, &a.ExecutionError, &a.DecidedAt, &a.ExpiresAt,
		&a.LastRemindedAt, &a.ReminderCount, &a.ExpiryRemindedAt, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		return model.PromotionApproval{}, mapErr(err)
	}
	a.Votes = []model.PromotionApprovalVote{}
	return a, nil
}

func (p *Postgres) loadApprovalVotes(ctx context.Context, approvalID uuid.UUID) ([]model.PromotionApprovalVote, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT approval_id, user_id, approver_email, approver_display_name, decision, comment, created_at
		FROM environment_approval_vote WHERE approval_id=$1 ORDER BY created_at ASC, user_id ASC`, approvalID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.PromotionApprovalVote{}
	for rows.Next() {
		var v model.PromotionApprovalVote
		if err := rows.Scan(&v.ApprovalID, &v.UserID, &v.ApproverEmail, &v.ApproverName, &v.Decision, &v.Comment, &v.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (p *Postgres) attachApprovalVotes(ctx context.Context, a *model.PromotionApproval) error {
	votes, err := p.loadApprovalVotes(ctx, a.ID)
	if err != nil {
		return err
	}
	a.Votes = votes
	return nil
}

// CreatePromotionApproval 创建待审批请求；同一 spec + 目标环境已有 PENDING 请求时复用已有记录。
func (p *Postgres) CreatePromotionApproval(ctx context.Context, a model.PromotionApproval) (model.PromotionApproval, error) {
	if a.RequiredApprovals < 1 {
		a.RequiredApprovals = 1
	}
	if a.Status == "" {
		a.Status = model.ApprovalPending
	}
	if a.ExpiresAt.IsZero() {
		a.ExpiresAt = time.Now().Add(24 * time.Hour)
	}
	row := p.pool.QueryRow(ctx, `
		INSERT INTO environment_approval (id, space_id, project_id, source_deployment_id, from_environment,
			target_environment, target_id, spec_id, image_digest, required_approvals, status, requested_by, requested_by_token_id, expires_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		ON CONFLICT (spec_id, target_environment) WHERE status = 'PENDING' DO NOTHING
		RETURNING `+approvalColumns,
		a.ID, a.SpaceID, a.ProjectID, a.SourceDeploymentID, a.FromEnvironment, a.TargetEnvironment,
		a.TargetID, a.SpecID, a.ImageDigest, a.RequiredApprovals, a.Status, a.RequestedBy, a.RequestedByTokenID, a.ExpiresAt)
	created, err := scanApproval(row)
	if errors.Is(err, store.ErrNotFound) {
		row = p.pool.QueryRow(ctx, `SELECT `+approvalColumns+`
			FROM environment_approval
			WHERE spec_id=$1 AND target_environment=$2 AND status='PENDING'`, a.SpecID, a.TargetEnvironment)
		created, err = scanApproval(row)
	}
	if err != nil {
		return model.PromotionApproval{}, err
	}
	if err := p.attachApprovalVotes(ctx, &created); err != nil {
		return model.PromotionApproval{}, err
	}
	return created, nil
}

func (p *Postgres) GetPromotionApproval(ctx context.Context, spaceID, projectID, approvalID uuid.UUID) (model.PromotionApproval, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+approvalColumns+`
		FROM environment_approval WHERE space_id=$1 AND project_id=$2 AND id=$3`,
		spaceID, projectID, approvalID)
	a, err := scanApproval(row)
	if err != nil {
		return model.PromotionApproval{}, err
	}
	if err := p.attachApprovalVotes(ctx, &a); err != nil {
		return model.PromotionApproval{}, err
	}
	return a, nil
}

func (p *Postgres) ListPromotionApprovals(ctx context.Context, spaceID, projectID uuid.UUID, status string, limit int) ([]model.PromotionApproval, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := p.pool.Query(ctx, `
		SELECT `+approvalColumns+`
		FROM environment_approval
		WHERE space_id=$1 AND project_id=$2 AND ($3='' OR status=$3)
		ORDER BY created_at DESC LIMIT $4`, spaceID, projectID, strings.ToUpper(strings.TrimSpace(status)), limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.PromotionApproval{}
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := p.attachApprovalVotes(ctx, &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// VotePromotionApproval 记录一名审批人的决定：REJECT 立即结束；APPROVE 达到 required_approvals 后转为 APPROVED。
func (p *Postgres) VotePromotionApproval(ctx context.Context, approvalID, userID uuid.UUID, email, displayName, decision, comment string, at time.Time) (model.PromotionApproval, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return model.PromotionApproval{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	a, err := scanApproval(tx.QueryRow(ctx, `SELECT `+approvalColumns+` FROM environment_approval WHERE id=$1 FOR UPDATE`, approvalID))
	if err != nil {
		return model.PromotionApproval{}, err
	}
	if a.Status != model.ApprovalPending {
		return model.PromotionApproval{}, store.ErrApprovalNotPending
	}
	if !a.ExpiresAt.IsZero() && !a.ExpiresAt.After(at) {
		return model.PromotionApproval{}, store.ErrApprovalNotPending
	}
	if a.RequestedBy != nil && *a.RequestedBy == userID {
		return model.PromotionApproval{}, store.ErrApprovalSelfVote
	}
	var voted bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM environment_approval_vote WHERE approval_id=$1 AND user_id=$2)`,
		approvalID, userID).Scan(&voted); err != nil {
		return model.PromotionApproval{}, mapErr(err)
	}
	if voted {
		return model.PromotionApproval{}, store.ErrApprovalAlreadyVoted
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO environment_approval_vote (approval_id, user_id, approver_email, approver_display_name, decision, comment, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		approvalID, userID, email, displayName, decision, comment, at); err != nil {
		return model.PromotionApproval{}, mapErr(err)
	}
	status := a.Status
	var decidedAt *time.Time
	if decision == model.ApprovalVoteReject {
		status = model.ApprovalRejected
		t := at
		decidedAt = &t
	} else {
		var approvals int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM environment_approval_vote WHERE approval_id=$1 AND decision='APPROVE'`, approvalID).Scan(&approvals); err != nil {
			return model.PromotionApproval{}, mapErr(err)
		}
		if approvals >= a.RequiredApprovals {
			status = model.ApprovalApproved
			t := at
			decidedAt = &t
		}
	}
	note := a.DecisionNote
	if strings.TrimSpace(comment) != "" {
		note = strings.TrimSpace(comment)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE environment_approval
		SET status=$2, decision_note=$3, decided_at=COALESCE($4, decided_at), updated_at=$5
		WHERE id=$1`, approvalID, status, note, decidedAt, at); err != nil {
		return model.PromotionApproval{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return model.PromotionApproval{}, err
	}
	a.Status = status
	a.DecisionNote = note
	a.DecidedAt = decidedAt
	a.UpdatedAt = at
	if err := p.attachApprovalVotes(ctx, &a); err != nil {
		return model.PromotionApproval{}, err
	}
	return a, nil
}

func (p *Postgres) CancelPromotionApproval(ctx context.Context, spaceID, projectID, approvalID uuid.UUID, note string, at time.Time) (model.PromotionApproval, error) {
	a, err := p.GetPromotionApproval(ctx, spaceID, projectID, approvalID)
	if err != nil {
		return model.PromotionApproval{}, err
	}
	if a.Status != model.ApprovalPending {
		return model.PromotionApproval{}, store.ErrApprovalNotPending
	}
	if !a.ExpiresAt.IsZero() && !a.ExpiresAt.After(at) {
		return model.PromotionApproval{}, store.ErrApprovalNotPending
	}
	note = strings.TrimSpace(note)
	if note == "" {
		note = "发起人取消"
	}
	row := p.pool.QueryRow(ctx, `
		UPDATE environment_approval
		SET status='CANCELED', decision_note=$4, decided_at=$5, updated_at=$5
		WHERE space_id=$1 AND project_id=$2 AND id=$3 AND status='PENDING'
		RETURNING `+approvalColumns, spaceID, projectID, approvalID, note, at)
	updated, err := scanApproval(row)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.PromotionApproval{}, store.ErrApprovalNotPending
		}
		return model.PromotionApproval{}, err
	}
	if err := p.attachApprovalVotes(ctx, &updated); err != nil {
		return model.PromotionApproval{}, err
	}
	return updated, nil
}

func (p *Postgres) SetPromotionApprovalExecution(ctx context.Context, approvalID uuid.UUID, deploymentID *uuid.UUID, execError string, at time.Time) (model.PromotionApproval, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE environment_approval
		SET deployment_id=$2, execution_error=$3, updated_at=$4
		WHERE id=$1
		RETURNING `+approvalColumns, approvalID, deploymentID, execError, at)
	updated, err := scanApproval(row)
	if err != nil {
		return model.PromotionApproval{}, err
	}
	if err := p.attachApprovalVotes(ctx, &updated); err != nil {
		return model.PromotionApproval{}, err
	}
	return updated, nil
}

// ExpirePromotionApprovals 原子把超时仍为 PENDING 的审批标记为 EXPIRED 并返回。
func (p *Postgres) ExpirePromotionApprovals(ctx context.Context, now time.Time) ([]model.PromotionApproval, error) {
	rows, err := p.pool.Query(ctx, `
		UPDATE environment_approval
		SET status='EXPIRED',
			decision_note=CASE WHEN decision_note='' THEN '审批超时自动过期' ELSE decision_note END,
			decided_at=$1, updated_at=$1
		WHERE status='PENDING' AND expires_at <= $1
		RETURNING `+approvalColumns, now)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.PromotionApproval{}
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := p.attachApprovalVotes(ctx, &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// RemindPromotionApproval 人工催办：锁定审批行，校验 PENDING/未过期/冷却时间后累加次数。
func (p *Postgres) RemindPromotionApproval(ctx context.Context, spaceID, projectID, approvalID uuid.UUID, at time.Time, cooldown time.Duration) (model.PromotionApproval, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return model.PromotionApproval{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	a, err := scanApproval(tx.QueryRow(ctx, `SELECT `+approvalColumns+`
		FROM environment_approval WHERE space_id=$1 AND project_id=$2 AND id=$3 FOR UPDATE`,
		spaceID, projectID, approvalID))
	if err != nil {
		return model.PromotionApproval{}, err
	}
	if a.Status != model.ApprovalPending {
		return model.PromotionApproval{}, store.ErrApprovalNotPending
	}
	if !a.ExpiresAt.IsZero() && !a.ExpiresAt.After(at) {
		return model.PromotionApproval{}, store.ErrApprovalNotPending
	}
	if a.LastRemindedAt != nil && at.Sub(*a.LastRemindedAt) < cooldown {
		return model.PromotionApproval{}, store.ErrApprovalRemindCool
	}
	updated, err := scanApproval(tx.QueryRow(ctx, `
		UPDATE environment_approval
		SET last_reminded_at=$2, reminder_count=reminder_count+1, updated_at=$2
		WHERE id=$1
		RETURNING `+approvalColumns, approvalID, at))
	if err != nil {
		return model.PromotionApproval{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return model.PromotionApproval{}, err
	}
	if err := p.attachApprovalVotes(ctx, &updated); err != nil {
		return model.PromotionApproval{}, err
	}
	return updated, nil
}

// ClaimPromotionApprovalReminders 原子领取即将过期的待审批请求：剩余时间不超过 TTL/4 与 1 小时较小值，
// 且已过 TTL 一半，每条请求只提醒一次；FOR UPDATE SKIP LOCKED 保证多副本不重复领取。
func (p *Postgres) ClaimPromotionApprovalReminders(ctx context.Context, now time.Time) ([]model.PromotionApproval, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `SELECT `+approvalColumns+`
		FROM environment_approval
		WHERE status='PENDING'
		  AND expiry_reminded_at IS NULL
		  AND expires_at > $1
		  AND created_at + (expires_at - created_at) / 2 <= $1
		  AND expires_at - $1 <= LEAST((expires_at - created_at) / 4, interval '1 hour')
		FOR UPDATE SKIP LOCKED`, now)
	if err != nil {
		return nil, mapErr(err)
	}
	out := []model.PromotionApproval{}
	ids := []uuid.UUID{}
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, a)
		ids = append(ids, a.ID)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(ids) == 0 {
		return out, nil
	}
	if _, err := tx.Exec(ctx, `
		UPDATE environment_approval
		SET expiry_reminded_at=$2, updated_at=GREATEST(updated_at, $2)
		WHERE id = ANY($1)`, ids, now); err != nil {
		return nil, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	for i := range out {
		t := now
		out[i].ExpiryRemindedAt = &t
		out[i].UpdatedAt = now
		if err := p.attachApprovalVotes(ctx, &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// GetProjectByID 跨空间按 ID 查找项目，供公开 Webhook 回调定位项目。
func (p *Postgres) GetProjectByID(ctx context.Context, projectID uuid.UUID) (model.Project, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+projectColumns+` FROM project WHERE id=$1`, projectID)
	return scanProject(row)
}

// UpdateProjectWebhook 更新 Webhook 开关、ref 白名单与可选密钥。
// secretEnc 为 nil 表示保留现有密文；非 nil 时覆盖（空字符串表示清除）。
func (p *Postgres) UpdateProjectWebhook(ctx context.Context, spaceID, projectID uuid.UUID, enabled bool, refs []string, secretEnc *string) (model.Project, error) {
	if refs == nil {
		refs = []string{}
	}
	row := p.pool.QueryRow(ctx, `
		UPDATE project
		SET webhook_enabled=$3, webhook_refs=$4,
			webhook_secret_enc=COALESCE($5, webhook_secret_enc), updated_at=now()
		WHERE space_id=$1 AND id=$2
		RETURNING `+projectColumns,
		spaceID, projectID, enabled, refs, secretEnc)
	return scanProject(row)
}

// MarkProjectWebhookTriggered 记录最近一次由 Webhook 成功触发的构建。
func (p *Postgres) MarkProjectWebhookTriggered(ctx context.Context, projectID, buildID uuid.UUID, at time.Time) error {
	tag, err := p.pool.Exec(ctx, `
		UPDATE project SET webhook_last_triggered_at=$2, webhook_last_build_id=$3, updated_at=now()
		WHERE id=$1`, projectID, at, buildID)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return store.ErrNotFound
	}
	return nil
}

// UpdateProjectPreview 更新项目的 PR/MR 预览环境开关、TTL 与增强配置。
func (p *Postgres) UpdateProjectPreview(ctx context.Context, spaceID, projectID uuid.UUID, enabled bool, ttlMinutes int, settings model.PreviewSettings) (model.Project, error) {
	if ttlMinutes < 15 {
		ttlMinutes = 1440
	}
	row := p.pool.QueryRow(ctx, `
		UPDATE project SET preview_enabled=$3, preview_ttl_minutes=$4,
			preview_env=$5, preview_replicas=$6, preview_cpu_request=$7, preview_cpu_limit=$8,
			preview_memory_request=$9, preview_memory_limit=$10,
			pr_gate_enabled=$11, pr_gate_required_approvals=$12, updated_at=now()
		WHERE space_id=$1 AND id=$2
		RETURNING `+projectColumns, spaceID, projectID, enabled, ttlMinutes,
		settings.Env, settings.Replicas, settings.CPURequest, settings.CPULimit,
		settings.MemoryRequest, settings.MemoryLimit, settings.GateEnabled, settings.GateRequiredApprovals)
	return scanProject(row)
}

const projectPreviewColumns = `id, space_id, project_id, provider, pr_number, title, source_branch, target_branch,
	ref, commit_sha, status, build_id, deployment_id, target_id, environment, namespace, app_name, host, url,
	error_code, error_detail, last_event_at, expires_at, expires_reminded_at,
	gate_status, gate_approvals, gate_required, gate_detail, gate_updated_at, gate_sha,
	closed_at, created_at, updated_at`

func scanProjectPreview(row pgx.Row) (model.ProjectPreview, error) {
	var p model.ProjectPreview
	err := row.Scan(&p.ID, &p.SpaceID, &p.ProjectID, &p.Provider, &p.PRNumber, &p.Title,
		&p.SourceBranch, &p.TargetBranch, &p.Ref, &p.CommitSHA, &p.Status, &p.BuildID, &p.DeploymentID,
		&p.TargetID, &p.Environment, &p.Namespace, &p.AppName, &p.Host, &p.URL,
		&p.ErrorCode, &p.ErrorDetail, &p.LastEventAt, &p.ExpiresAt, &p.ExpiresRemindedAt,
		&p.GateStatus, &p.GateApprovals, &p.GateRequired, &p.GateDetail, &p.GateUpdatedAt, &p.GateSHA,
		&p.ClosedAt, &p.CreatedAt, &p.UpdatedAt)
	return p, mapErr(err)
}

// UpsertProjectPreview 按 (project_id, pr_number) 创建或刷新预览记录；重开时保留旧部署 ID 以便后续清理。
func (p *Postgres) UpsertProjectPreview(ctx context.Context, in model.ProjectPreview) (model.ProjectPreview, error) {
	if in.ID == uuid.Nil {
		in.ID = uuid.New()
	}
	if in.Status == "" {
		in.Status = model.PreviewPending
	}
	if in.CreatedAt.IsZero() {
		in.CreatedAt = in.LastEventAt
	}
	if in.UpdatedAt.IsZero() {
		in.UpdatedAt = in.LastEventAt
	}
	row := p.pool.QueryRow(ctx, `
		INSERT INTO project_preview (id, space_id, project_id, provider, pr_number, title, source_branch,
			target_branch, ref, commit_sha, status, build_id, deployment_id, target_id, environment, namespace,
			app_name, host, url, error_code, error_detail, last_event_at, expires_at, closed_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,NULL,$24,$25)
		ON CONFLICT (project_id, pr_number) DO UPDATE SET
			provider=EXCLUDED.provider, title=EXCLUDED.title, source_branch=EXCLUDED.source_branch,
			target_branch=EXCLUDED.target_branch, ref=EXCLUDED.ref, commit_sha=EXCLUDED.commit_sha,
			status=EXCLUDED.status, build_id=EXCLUDED.build_id,
			deployment_id=COALESCE(EXCLUDED.deployment_id, project_preview.deployment_id),
			target_id=EXCLUDED.target_id, environment=EXCLUDED.environment, namespace=EXCLUDED.namespace,
			app_name=EXCLUDED.app_name, host=EXCLUDED.host, url=EXCLUDED.url,
			error_code='', error_detail='', last_event_at=EXCLUDED.last_event_at,
			expires_at=EXCLUDED.expires_at, expires_reminded_at=NULL,
			gate_status='', gate_approvals=0, gate_required=0, gate_detail='', gate_updated_at=NULL, gate_sha='',
			closed_at=NULL, updated_at=EXCLUDED.updated_at
		RETURNING `+projectPreviewColumns,
		in.ID, in.SpaceID, in.ProjectID, in.Provider, in.PRNumber, in.Title, in.SourceBranch,
		in.TargetBranch, in.Ref, in.CommitSHA, in.Status, in.BuildID, in.DeploymentID, in.TargetID,
		in.Environment, in.Namespace, in.AppName, in.Host, in.URL, in.ErrorCode, in.ErrorDetail,
		in.LastEventAt, in.ExpiresAt, in.CreatedAt, in.UpdatedAt)
	return scanProjectPreview(row)
}

func (p *Postgres) GetProjectPreviewByNumber(ctx context.Context, projectID uuid.UUID, prNumber int) (model.ProjectPreview, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+projectPreviewColumns+`
		FROM project_preview WHERE project_id=$1 AND pr_number=$2`, projectID, prNumber)
	return scanProjectPreview(row)
}

func (p *Postgres) GetProjectPreviewByBuild(ctx context.Context, buildID uuid.UUID) (model.ProjectPreview, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+projectPreviewColumns+`
		FROM project_preview WHERE build_id=$1 ORDER BY updated_at DESC LIMIT 1`, buildID)
	return scanProjectPreview(row)
}

func (p *Postgres) UpdateProjectPreviewDeploy(ctx context.Context, id uuid.UUID, status string, deploymentID *uuid.UUID, url, errorCode, errorDetail string, at time.Time) (model.ProjectPreview, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE project_preview
		SET status=$2, deployment_id=COALESCE($3, deployment_id), url=$4,
			error_code=$5, error_detail=$6, updated_at=$7
		WHERE id=$1
		RETURNING `+projectPreviewColumns,
		id, status, deploymentID, url, errorCode, errorDetail, at)
	return scanProjectPreview(row)
}

func (p *Postgres) UpdateProjectPreviewGate(ctx context.Context, id uuid.UUID, status string, approvals, required int, detail, sha string, at time.Time) (model.ProjectPreview, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE project_preview
		SET gate_status=$2, gate_approvals=$3, gate_required=$4, gate_detail=$5,
			gate_sha=$6, gate_updated_at=$7, updated_at=$7
		WHERE id=$1
		RETURNING `+projectPreviewColumns,
		id, status, approvals, required, detail, sha, at)
	return scanProjectPreview(row)
}

func (p *Postgres) RenewProjectPreview(ctx context.Context, id uuid.UUID, expiresAt, at time.Time) (model.ProjectPreview, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE project_preview
		SET expires_at=$2, expires_reminded_at=NULL, updated_at=$3
		WHERE id=$1 AND status NOT IN ('CLOSED','EXPIRED')
		RETURNING `+projectPreviewColumns, id, expiresAt, at)
	return scanProjectPreview(row)
}

func (p *Postgres) CloseProjectPreview(ctx context.Context, id uuid.UUID, status, errorDetail string, at time.Time) (model.ProjectPreview, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE project_preview
		SET status=$2, error_detail=CASE WHEN $3='' THEN error_detail ELSE $3 END,
			closed_at=$4, updated_at=$4
		WHERE id=$1
		RETURNING `+projectPreviewColumns, id, status, errorDetail, at)
	return scanProjectPreview(row)
}

func (p *Postgres) ListProjectPreviews(ctx context.Context, spaceID, projectID uuid.UUID, limit int) ([]model.ProjectPreview, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	rows, err := p.pool.Query(ctx, `SELECT `+projectPreviewColumns+`
		FROM project_preview WHERE space_id=$1 AND project_id=$2
		ORDER BY updated_at DESC LIMIT $3`, spaceID, projectID, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.ProjectPreview{}
	for rows.Next() {
		item, err := scanProjectPreview(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// ClaimExpiredProjectPreviews 原子把到期未关闭的预览标记为 EXPIRED，返回需要清理资源的记录。
func (p *Postgres) ClaimExpiredProjectPreviews(ctx context.Context, now time.Time, limit int) ([]model.ProjectPreview, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := p.pool.Query(ctx, `
		UPDATE project_preview
		SET status='EXPIRED', closed_at=$1, updated_at=$1
		WHERE id IN (
			SELECT id FROM project_preview
			WHERE status NOT IN ('CLOSED','EXPIRED') AND expires_at <= $1
			ORDER BY expires_at ASC LIMIT $2
			FOR UPDATE SKIP LOCKED
		)
		RETURNING `+projectPreviewColumns, now, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.ProjectPreview{}
	for rows.Next() {
		item, err := scanProjectPreview(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// ClaimExpiringProjectPreviews 原子领取即将到期且未提醒过的活跃预览并标记 expires_reminded_at。
func (p *Postgres) ClaimExpiringProjectPreviews(ctx context.Context, now, before time.Time, limit int) ([]model.ProjectPreview, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := p.pool.Query(ctx, `
		UPDATE project_preview
		SET expires_reminded_at=$1, updated_at=$1
		WHERE id IN (
			SELECT id FROM project_preview
			WHERE status IN ('PENDING','DEPLOYING','ACTIVE')
				AND expires_at > $1 AND expires_at <= $2 AND expires_reminded_at IS NULL
			ORDER BY expires_at ASC LIMIT $3
			FOR UPDATE SKIP LOCKED
		)
		RETURNING `+projectPreviewColumns, now, before, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.ProjectPreview{}
	for rows.Next() {
		item, err := scanProjectPreview(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (p *Postgres) GetOnboardingState(ctx context.Context, spaceID, userID uuid.UUID) (model.OnboardingState, error) {
	var state model.OnboardingState
	err := p.pool.QueryRow(ctx, `
		SELECT space_id, user_id, skipped_at, completed_at, updated_at
		FROM onboarding_state WHERE space_id=$1 AND user_id=$2`, spaceID, userID).
		Scan(&state.SpaceID, &state.UserID, &state.SkippedAt, &state.CompletedAt, &state.UpdatedAt)
	return state, mapErr(err)
}

func (p *Postgres) UpsertOnboardingState(ctx context.Context, state model.OnboardingState) (model.OnboardingState, error) {
	var out model.OnboardingState
	err := p.pool.QueryRow(ctx, `
		INSERT INTO onboarding_state (space_id, user_id, skipped_at, completed_at, updated_at)
		VALUES ($1,$2,$3,$4,now())
		ON CONFLICT (space_id, user_id) DO UPDATE
		SET skipped_at=EXCLUDED.skipped_at, completed_at=EXCLUDED.completed_at, updated_at=now()
		RETURNING space_id, user_id, skipped_at, completed_at, updated_at`,
		state.SpaceID, state.UserID, state.SkippedAt, state.CompletedAt).
		Scan(&out.SpaceID, &out.UserID, &out.SkippedAt, &out.CompletedAt, &out.UpdatedAt)
	return out, mapErr(err)
}

// purgeDemoResources 删除示例项目产生的部署、计划、规格与构建，保留项目本身。
func (p *Postgres) purgeDemoResources(ctx context.Context, tx pgx.Tx, spaceID, projectID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `DELETE FROM deployment WHERE space_id=$1 AND project_id=$2`, spaceID, projectID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM deploy_plan
		WHERE space_id=$1 AND spec_id IN (SELECT id FROM deployment_spec WHERE project_id=$2)`,
		spaceID, projectID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM deployment_spec WHERE space_id=$1 AND project_id=$2`, spaceID, projectID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM build WHERE space_id=$1 AND project_id=$2`, spaceID, projectID)
	return err
}

func (p *Postgres) ResetDemoProject(ctx context.Context, spaceID, projectID uuid.UUID) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := p.purgeDemoResources(ctx, tx, spaceID, projectID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Postgres) DeleteDemoProject(ctx context.Context, spaceID, projectID uuid.UUID) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := p.purgeDemoResources(ctx, tx, spaceID, projectID); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM project WHERE space_id=$1 AND id=$2`, spaceID, projectID)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return store.ErrNotFound
	}
	return tx.Commit(ctx)
}

const buildColumns = `id, space_id, project_id, commit_sha, snapshot_hash, ref, ref_kind, idempotency_key,
	status, error_code, error_detail, config_json, build_args, snapshot_bytes, runner_id, claim_count,
	cancel_requested, lease_expires_at, started_at, finished_at, created_at, updated_at`

func scanBuild(row pgx.Row) (model.Build, error) {
	var b model.Build
	var config, args []byte
	err := row.Scan(&b.ID, &b.SpaceID, &b.ProjectID, &b.CommitSHA, &b.SnapshotHash, &b.Ref, &b.RefKind,
		&b.IdempotencyKey, &b.Status, &b.ErrorCode, &b.ErrorDetail, &config, &args,
		&b.SnapshotBytes, &b.RunnerID, &b.ClaimCount, &b.CancelRequested, &b.LeaseExpiresAt,
		&b.StartedAt, &b.FinishedAt, &b.CreatedAt, &b.UpdatedAt)
	if err != nil {
		return model.Build{}, mapErr(err)
	}
	b.ConfigJSON = config
	b.BuildArgs = args
	return b, nil
}

func (p *Postgres) CreateBuild(ctx context.Context, b model.Build) (model.Build, bool, error) {
	if len(b.ConfigJSON) == 0 {
		b.ConfigJSON = json.RawMessage(`{}`)
	}
	if len(b.BuildArgs) == 0 {
		b.BuildArgs = json.RawMessage(`{}`)
	}
	row := p.pool.QueryRow(ctx, `
		INSERT INTO build (id, space_id, project_id, commit_sha, snapshot_hash, ref, ref_kind, idempotency_key,
			status, config_json, build_args)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
		ON CONFLICT (idempotency_key) DO NOTHING
		RETURNING `+buildColumns,
		b.ID, b.SpaceID, b.ProjectID, b.CommitSHA, b.SnapshotHash, b.Ref, b.RefKind, b.IdempotencyKey,
		b.Status, b.ConfigJSON, b.BuildArgs)
	created, err := scanBuild(row)
	if err == nil {
		return created, false, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return model.Build{}, false, err
	}
	existing, err := p.GetBuildByIdempotencyKey(ctx, b.IdempotencyKey)
	if err != nil {
		return model.Build{}, false, err
	}
	return existing, true, nil
}

func (p *Postgres) GetBuild(ctx context.Context, buildID uuid.UUID) (model.Build, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+buildColumns+` FROM build WHERE id=$1`, buildID)
	return scanBuild(row)
}

func (p *Postgres) GetBuildByIdempotencyKey(ctx context.Context, key string) (model.Build, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+buildColumns+` FROM build WHERE idempotency_key=$1`, key)
	return scanBuild(row)
}

func (p *Postgres) ListBuildsByProject(ctx context.Context, projectID uuid.UUID, limit int) ([]model.Build, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := p.pool.Query(ctx, `SELECT `+buildColumns+` FROM build WHERE project_id=$1 ORDER BY created_at DESC LIMIT $2`, projectID, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.Build{}
	for rows.Next() {
		b, err := scanBuild(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// maxBuildClaimAttempts 是同一构建被 Runner 领取的上限；连续租约过期说明 Runner
// 无法稳定执行该任务，收敛为失败而不是无限重领。
const maxBuildClaimAttempts = 3

// ClaimBuild 领取 QUEUED，或重新领取租约已过期的 BUILDING/PUSHING（Runner 崩溃）。
// 过期且已取消/超过重试上限的构建先收敛为 FAILED；项目并发达到上限时跳过该项目的排队构建。
func (p *Postgres) ClaimBuild(ctx context.Context, runnerID string, lease time.Duration) (model.Build, bool, error) {
	if err := p.failExpiredBuilds(ctx, maxBuildClaimAttempts); err != nil {
		return model.Build{}, false, err
	}

	row := p.pool.QueryRow(ctx, `
		UPDATE build
		SET status='BUILDING', runner_id=$1, lease_expires_at=now() + make_interval(secs => $2),
			claim_count=claim_count + 1,
			started_at=COALESCE(started_at, now()), updated_at=now()
		WHERE id = (
			SELECT b.id FROM build b
			WHERE (b.status='QUEUED'
			       OR (b.status IN ('BUILDING', 'PUSHING')
			           AND b.lease_expires_at IS NOT NULL AND b.lease_expires_at < now()))
			  AND NOT b.cancel_requested
			  AND (
			      COALESCE((SELECT pr.max_concurrent_builds FROM project pr WHERE pr.id=b.project_id), 0) = 0
			      OR (
			          SELECT count(*) FROM build active
			          WHERE active.project_id=b.project_id
			            AND active.id <> b.id
			            AND active.status IN ('BUILDING', 'PUSHING')
			            AND (active.lease_expires_at IS NULL OR active.lease_expires_at >= now())
			      ) < (SELECT pr.max_concurrent_builds FROM project pr WHERE pr.id=b.project_id)
			  )
			ORDER BY (b.status <> 'QUEUED'), b.created_at
			FOR UPDATE SKIP LOCKED
			LIMIT 1
		)
		RETURNING `+buildColumns, runnerID, int(lease.Seconds()))
	b, err := scanBuild(row)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.Build{}, false, nil
		}
		return model.Build{}, false, err
	}
	return b, true, nil
}

func (p *Postgres) failExpiredBuilds(ctx context.Context, maxAttempts int) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE build
		SET status='FAILED',
			error_code=CASE WHEN cancel_requested THEN 'CANCELED' ELSE 'BUILD_LEASE_EXPIRED' END,
			error_detail=CASE WHEN cancel_requested
				THEN 'build canceled after runner lease expired'
				ELSE 'Runner 租约连续过期，构建已回收为失败，请重新触发' END,
			finished_at=now(), lease_expires_at=NULL, updated_at=now()
		WHERE status IN ('BUILDING', 'PUSHING')
		  AND lease_expires_at IS NOT NULL AND lease_expires_at < now()
		  AND (cancel_requested OR claim_count >= $1)`, maxAttempts)
	return mapErr(err)
}

// RecoverExpiredBuilds 由控制面后台定时调用：已取消或重试耗尽的过期构建收敛为 FAILED，
// 其余过期构建放回 QUEUED 等待 Runner 重新领取。多副本并发执行安全。
func (p *Postgres) RecoverExpiredBuilds(ctx context.Context) (failed int64, requeued int64, err error) {
	row := p.pool.QueryRow(ctx, `
		WITH recovered AS (
			UPDATE build
			SET status='FAILED',
				error_code=CASE WHEN cancel_requested THEN 'CANCELED' ELSE 'BUILD_LEASE_EXPIRED' END,
				error_detail=CASE WHEN cancel_requested
					THEN 'build canceled after runner lease expired'
					ELSE 'Runner 租约连续过期，构建已回收为失败，请重新触发' END,
				finished_at=now(), lease_expires_at=NULL, updated_at=now()
			WHERE status IN ('BUILDING', 'PUSHING')
			  AND lease_expires_at IS NOT NULL AND lease_expires_at < now()
			  AND (cancel_requested OR claim_count >= $1)
			RETURNING 1
		)
		SELECT count(*) FROM recovered`, maxBuildClaimAttempts)
	if err := row.Scan(&failed); err != nil {
		return 0, 0, mapErr(err)
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE build
		SET status='QUEUED', runner_id='', lease_expires_at=NULL, started_at=NULL, updated_at=now()
		WHERE status IN ('BUILDING', 'PUSHING')
		  AND lease_expires_at IS NOT NULL AND lease_expires_at < now()
		  AND cancel_requested = false AND claim_count < $1`, maxBuildClaimAttempts)
	if err != nil {
		return failed, 0, mapErr(err)
	}
	return failed, tag.RowsAffected(), nil
}

func (p *Postgres) UpdateBuildStatus(ctx context.Context, buildID uuid.UUID, from, to, errorCode, errorDetail string, finished bool) (model.Build, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE build SET status=$3, error_code=$4, error_detail=$5,
			finished_at=CASE WHEN $6 THEN now() ELSE finished_at END,
			lease_expires_at=CASE WHEN $6 THEN NULL ELSE lease_expires_at END,
			updated_at=now()
		WHERE id=$1 AND ($2='' OR status=$2)
		RETURNING `+buildColumns,
		buildID, from, to, errorCode, errorDetail, finished)
	b, err := scanBuild(row)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.Build{}, store.ErrConflict
		}
		return model.Build{}, err
	}
	return b, nil
}

func (p *Postgres) UpdateBuildStage(ctx context.Context, buildID uuid.UUID, from, to string) (model.Build, error) {
	return p.UpdateBuildStatus(ctx, buildID, from, to, "", "", false)
}

func (p *Postgres) UpdateBuildSnapshot(ctx context.Context, buildID uuid.UUID, snapshotHash string, size int64) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE build SET snapshot_hash=COALESCE(NULLIF($2,''), snapshot_hash), snapshot_bytes=$3, updated_at=now()
		WHERE id=$1`, buildID, snapshotHash, size)
	return mapErr(err)
}

func (p *Postgres) SetBuildCanceled(ctx context.Context, buildID uuid.UUID) (model.Build, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE build SET cancel_requested=true,
			status=CASE WHEN status='QUEUED' THEN 'FAILED' ELSE status END,
			error_code=CASE WHEN status='QUEUED' THEN 'CANCELED' ELSE error_code END,
			error_detail=CASE WHEN status='QUEUED' THEN 'build canceled before start' ELSE error_detail END,
			finished_at=CASE WHEN status='QUEUED' THEN now() ELSE finished_at END,
			updated_at=now()
		WHERE id=$1
		RETURNING `+buildColumns, buildID)
	return scanBuild(row)
}

func (p *Postgres) HeartbeatBuild(ctx context.Context, buildID uuid.UUID, runnerID string, lease time.Duration) (bool, error) {
	var cancel bool
	err := p.pool.QueryRow(ctx, `
		UPDATE build SET lease_expires_at=now() + make_interval(secs => $3), updated_at=now()
		WHERE id=$1 AND runner_id=$2 AND status IN ('BUILDING','PUSHING')
		RETURNING cancel_requested`, buildID, runnerID, int(lease.Seconds())).Scan(&cancel)
	if err != nil {
		return false, mapErr(err)
	}
	return cancel, nil
}

const runnerColumns = `id, version, hostname, draining, last_seen_at, created_at, updated_at,
	token_hash, token_prefix, token_created_at, token_last_used_at, token_revoked_at`

func scanRunner(row pgx.Row) (model.Runner, error) {
	var r model.Runner
	err := row.Scan(&r.ID, &r.Version, &r.Hostname, &r.Draining, &r.LastSeenAt, &r.CreatedAt, &r.UpdatedAt,
		&r.TokenHash, &r.TokenPrefix, &r.TokenCreatedAt, &r.TokenLastUsedAt, &r.TokenRevokedAt)
	if err != nil {
		return model.Runner{}, mapErr(err)
	}
	r.HasToken = r.TokenHash != ""
	return r, nil
}

// UpsertRunnerHeartbeat 首次上报时注册 Runner，后续刷新心跳并保留已有版本/主机名。
func (p *Postgres) UpsertRunnerHeartbeat(ctx context.Context, runnerID, version, hostname string, at time.Time) (model.Runner, error) {
	row := p.pool.QueryRow(ctx, `
		INSERT INTO runner (id, version, hostname, last_seen_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $5)
		ON CONFLICT (id) DO UPDATE SET
			version = COALESCE(NULLIF(EXCLUDED.version, ''), runner.version),
			hostname = COALESCE(NULLIF(EXCLUDED.hostname, ''), runner.hostname),
			last_seen_at = EXCLUDED.last_seen_at,
			updated_at = EXCLUDED.updated_at
		RETURNING `+runnerColumns, runnerID, version, hostname, at, at)
	return scanRunner(row)
}

func (p *Postgres) ListRunners(ctx context.Context) ([]model.Runner, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT r.id, r.version, r.hostname, r.draining, r.last_seen_at, r.created_at, r.updated_at,
			r.token_hash, r.token_prefix, r.token_created_at, r.token_last_used_at, r.token_revoked_at,
			(SELECT b.id FROM build b
			 WHERE b.runner_id = r.id AND b.status IN ('BUILDING','PUSHING')
			 ORDER BY b.created_at DESC LIMIT 1)
		FROM runner r
		ORDER BY r.last_seen_at DESC`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.Runner{}
	for rows.Next() {
		var r model.Runner
		if err := rows.Scan(&r.ID, &r.Version, &r.Hostname, &r.Draining, &r.LastSeenAt, &r.CreatedAt, &r.UpdatedAt,
			&r.TokenHash, &r.TokenPrefix, &r.TokenCreatedAt, &r.TokenLastUsedAt, &r.TokenRevokedAt,
			&r.ActiveBuildID); err != nil {
			return nil, mapErr(err)
		}
		r.HasToken = r.TokenHash != ""
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *Postgres) SetRunnerDraining(ctx context.Context, runnerID string, draining bool) (model.Runner, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE runner SET draining=$2, updated_at=now()
		WHERE id=$1
		RETURNING `+runnerColumns, runnerID, draining)
	return scanRunner(row)
}

// IssueRunnerToken 为指定 Runner ID 签发或轮换独立 Token；不存在的 Runner 会先建离线占位记录。
func (p *Postgres) IssueRunnerToken(ctx context.Context, runnerID, tokenHash, tokenPrefix string, at time.Time) (model.Runner, bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return model.Runner{}, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var hadToken bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM runner WHERE id=$1 AND token_hash <> '')`, runnerID).Scan(&hadToken); err != nil {
		return model.Runner{}, false, mapErr(err)
	}
	row := tx.QueryRow(ctx, `
		INSERT INTO runner (id, token_hash, token_prefix, token_created_at, last_seen_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, to_timestamp(0), $4, $4)
		ON CONFLICT (id) DO UPDATE SET
			token_hash = EXCLUDED.token_hash,
			token_prefix = EXCLUDED.token_prefix,
			token_created_at = EXCLUDED.token_created_at,
			token_last_used_at = NULL,
			token_revoked_at = NULL,
			updated_at = EXCLUDED.updated_at
		RETURNING `+runnerColumns, runnerID, tokenHash, tokenPrefix, at)
	updated, err := scanRunner(row)
	if err != nil {
		return model.Runner{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return model.Runner{}, false, err
	}
	return updated, hadToken, nil
}

// RevokeRunnerToken 吊销独立 Token；下次使用旧 Token 将返回 401。
func (p *Postgres) RevokeRunnerToken(ctx context.Context, runnerID string, at time.Time) (model.Runner, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE runner
		SET token_hash='', token_revoked_at=$2, updated_at=$2
		WHERE id=$1 AND token_hash <> ''
		RETURNING `+runnerColumns, runnerID, at)
	return scanRunner(row)
}

// VerifyRunnerToken 查找未吊销的独立 Token；token_last_used_at 每分钟最多刷新一次，避免每次轮询写库。
func (p *Postgres) VerifyRunnerToken(ctx context.Context, tokenHash string, at time.Time) (model.Runner, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE runner
		SET token_last_used_at = CASE
				WHEN token_last_used_at IS NULL OR token_last_used_at < $2::timestamptz - interval '1 minute' THEN $2
				ELSE token_last_used_at
			END
		WHERE token_hash=$1 AND token_hash <> '' AND token_revoked_at IS NULL
		RETURNING `+runnerColumns, tokenHash, at)
	return scanRunner(row)
}

func (p *Postgres) AppendBuildLogs(ctx context.Context, buildID uuid.UUID, lines []string) error {
	if len(lines) == 0 {
		return nil
	}
	batch := &pgx.Batch{}
	for _, line := range lines {
		batch.Queue(`INSERT INTO build_log (build_id, line) VALUES ($1,$2)`, buildID, line)
	}
	results := p.pool.SendBatch(ctx, batch)
	defer results.Close()
	for range lines {
		if _, err := results.Exec(); err != nil {
			return mapErr(err)
		}
	}
	return nil
}

func (p *Postgres) ListBuildLogs(ctx context.Context, buildID uuid.UUID, afterID int64, limit int) ([]model.BuildLog, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := p.pool.Query(ctx, `
		SELECT id, build_id, line, created_at FROM build_log
		WHERE build_id=$1 AND id>$2 ORDER BY id LIMIT $3`, buildID, afterID, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.BuildLog{}
	for rows.Next() {
		var l model.BuildLog
		if err := rows.Scan(&l.ID, &l.BuildID, &l.Line, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

const imageArtifactColumns = `id, build_id, registry, repository, tag, tags, dockerfile_path, digest, size,
	sbom_format, sbom_digest, sbom_json, sbom_component_count,
	attestation_payload, attestation_signature, attestation_key_id, attestation_algorithm, signed_at, created_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanImageArtifact(row rowScanner) (model.ImageArtifact, error) {
	var a model.ImageArtifact
	var sbom, payload []byte
	err := row.Scan(&a.ID, &a.BuildID, &a.Registry, &a.Repository, &a.Tag, &a.Tags, &a.DockerfilePath, &a.Digest, &a.Size,
		&a.SBOMFormat, &a.SBOMDigest, &sbom, &a.SBOMComponentCount,
		&payload, &a.AttestationSignature, &a.AttestationKeyID, &a.AttestationAlgorithm, &a.SignedAt, &a.CreatedAt)
	if len(sbom) > 0 {
		a.SBOMJSON = sbom
	}
	if len(payload) > 0 {
		a.AttestationPayload = payload
	}
	return a, mapErr(err)
}

func nullableJSON(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return []byte(raw)
}

func (p *Postgres) InsertImageArtifact(ctx context.Context, a model.ImageArtifact) (model.ImageArtifact, error) {
	if len(a.Tags) == 0 && a.Tag != "" {
		a.Tags = []string{a.Tag}
	}
	var created time.Time
	err := p.pool.QueryRow(ctx, `
		INSERT INTO image_artifact (build_id, registry, repository, tag, tags, dockerfile_path, digest, size,
			sbom_format, sbom_digest, sbom_json, sbom_component_count)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		RETURNING id, created_at`,
		a.BuildID, a.Registry, a.Repository, a.Tag, a.Tags, a.DockerfilePath, a.Digest, a.Size,
		a.SBOMFormat, a.SBOMDigest, nullableJSON(a.SBOMJSON), a.SBOMComponentCount).
		Scan(&a.ID, &created)
	a.CreatedAt = created
	return a, mapErr(err)
}

// UpdateImageArtifactAttestation 持久化平台签名证明与最新 SBOM 元数据。
func (p *Postgres) UpdateImageArtifactAttestation(ctx context.Context, a model.ImageArtifact) (model.ImageArtifact, error) {
	tag, err := p.pool.Exec(ctx, `
		UPDATE image_artifact SET
			sbom_format=$2, sbom_digest=$3, sbom_json=$4, sbom_component_count=$5,
			attestation_payload=$6, attestation_signature=$7, attestation_key_id=$8,
			attestation_algorithm=$9, signed_at=$10
		WHERE id=$1`,
		a.ID, a.SBOMFormat, a.SBOMDigest, nullableJSON(a.SBOMJSON), a.SBOMComponentCount,
		nullableJSON(a.AttestationPayload), a.AttestationSignature, a.AttestationKeyID,
		a.AttestationAlgorithm, a.SignedAt)
	if err != nil {
		return model.ImageArtifact{}, mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return model.ImageArtifact{}, store.ErrNotFound
	}
	return a, nil
}

func (p *Postgres) ListArtifactsByBuild(ctx context.Context, buildID uuid.UUID) ([]model.ImageArtifact, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+imageArtifactColumns+`
		FROM image_artifact WHERE build_id=$1 ORDER BY created_at DESC`, buildID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.ImageArtifact{}
	for rows.Next() {
		a, err := scanImageArtifact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListProjectImages 返回项目下每个 (repository, dockerfile_path) 最近一次成功构建的镜像。
func (p *Postgres) ListProjectImages(ctx context.Context, projectID uuid.UUID) ([]model.ProjectImage, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT DISTINCT ON (a.repository, a.dockerfile_path)
			a.id, a.build_id, a.registry, a.repository, a.tag, a.tags, a.dockerfile_path, a.digest, a.size,
			a.sbom_format, a.sbom_digest, a.sbom_json, a.sbom_component_count,
			a.attestation_payload, a.attestation_signature, a.attestation_key_id, a.attestation_algorithm,
			a.signed_at, a.created_at,
			b.commit_sha, b.ref, b.created_at
		FROM image_artifact a
		JOIN build b ON b.id = a.build_id
		WHERE b.project_id=$1 AND b.status='SUCCEEDED'
		ORDER BY a.repository, a.dockerfile_path, a.created_at DESC, a.id DESC`, projectID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.ProjectImage{}
	for rows.Next() {
		var img model.ProjectImage
		var sbom, payload []byte
		if err := rows.Scan(&img.ID, &img.BuildID, &img.Registry, &img.Repository, &img.Tag, &img.Tags,
			&img.DockerfilePath, &img.Digest, &img.Size,
			&img.SBOMFormat, &img.SBOMDigest, &sbom, &img.SBOMComponentCount,
			&payload, &img.AttestationSignature, &img.AttestationKeyID, &img.AttestationAlgorithm,
			&img.SignedAt, &img.CreatedAt,
			&img.CommitSHA, &img.Ref, &img.BuildCreatedAt); err != nil {
			return nil, err
		}
		if len(sbom) > 0 {
			img.SBOMJSON = sbom
		}
		if len(payload) > 0 {
			img.AttestationPayload = payload
		}
		out = append(out, img)
	}
	return out, rows.Err()
}

// MetricsCounts 聚合 /metrics 所需的数据库计数（跨副本一致）。
// 错误码只统计最近 24 小时，避免标签随时间无限增长。
func (p *Postgres) MetricsCounts(ctx context.Context) (map[string]int64, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT 'build.status.' || status, count(*) FROM build GROUP BY status
		UNION ALL
		SELECT 'deployment.status.' || status, count(*) FROM deployment GROUP BY status
		UNION ALL
		SELECT 'build.error.' || error_code, count(*) FROM build
		WHERE error_code <> '' AND finished_at > now() - interval '24 hours'
		GROUP BY error_code
		UNION ALL
		SELECT 'deployment.error.' || error_code, count(*) FROM deployment
		WHERE error_code <> '' AND finished_at > now() - interval '24 hours'
		GROUP BY error_code`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var key string
		var value int64
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		out[key] = value
	}
	return out, rows.Err()
}

var _ store.Store = (*Postgres)(nil)

// ---- M2：AppSpec / DeployPlan ----

const deploymentSpecColumns = `id, space_id, project_id, image_artifact_id, revision, app_spec_json,
	app_spec_hash, evidence_json, evidence_hash, validation_json, status, ai_provider, ai_model,
	environment_name, created_by, created_at, updated_at`

func scanDeploymentSpec(row pgx.Row) (model.DeploymentSpec, error) {
	var s model.DeploymentSpec
	var appSpec, evidence, validation []byte
	err := row.Scan(&s.ID, &s.SpaceID, &s.ProjectID, &s.ImageArtifactID, &s.Revision, &appSpec,
		&s.AppSpecHash, &evidence, &s.EvidenceHash, &validation, &s.Status, &s.AIProvider, &s.AIModel,
		&s.Environment, &s.CreatedBy, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return model.DeploymentSpec{}, mapErr(err)
	}
	s.AppSpecJSON = appSpec
	s.EvidenceJSON = evidence
	s.ValidationJSON = validation
	return s, nil
}

func (p *Postgres) CreateDeploymentSpec(ctx context.Context, spec model.DeploymentSpec) (model.DeploymentSpec, error) {
	if len(spec.AppSpecJSON) == 0 {
		spec.AppSpecJSON = json.RawMessage(`{}`)
	}
	if len(spec.EvidenceJSON) == 0 {
		spec.EvidenceJSON = json.RawMessage(`{}`)
	}
	if len(spec.ValidationJSON) == 0 {
		spec.ValidationJSON = json.RawMessage(`{}`)
	}
	row := p.pool.QueryRow(ctx, `
		INSERT INTO deployment_spec (space_id, project_id, image_artifact_id, revision, app_spec_json,
			app_spec_hash, evidence_json, evidence_hash, validation_json, status, ai_provider, ai_model,
			environment_name, created_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		RETURNING `+deploymentSpecColumns,
		spec.SpaceID, spec.ProjectID, spec.ImageArtifactID, spec.Revision, spec.AppSpecJSON,
		spec.AppSpecHash, spec.EvidenceJSON, spec.EvidenceHash, spec.ValidationJSON, spec.Status,
		spec.AIProvider, spec.AIModel, spec.Environment, spec.CreatedBy)
	return scanDeploymentSpec(row)
}

func (p *Postgres) GetDeploymentSpec(ctx context.Context, specID uuid.UUID) (model.DeploymentSpec, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+deploymentSpecColumns+` FROM deployment_spec WHERE id=$1`, specID)
	return scanDeploymentSpec(row)
}

func (p *Postgres) LatestDeploymentSpec(ctx context.Context, projectID uuid.UUID) (model.DeploymentSpec, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+deploymentSpecColumns+`
		FROM deployment_spec WHERE project_id=$1 ORDER BY revision DESC LIMIT 1`, projectID)
	return scanDeploymentSpec(row)
}

func (p *Postgres) UpdateDeploymentSpec(ctx context.Context, spec model.DeploymentSpec) (model.DeploymentSpec, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE deployment_spec
		SET app_spec_json=$2, app_spec_hash=$3, evidence_json=$4, evidence_hash=$5,
			validation_json=$6, status=$7, ai_provider=$8, ai_model=$9, updated_at=now()
		WHERE id=$1
		RETURNING `+deploymentSpecColumns,
		spec.ID, spec.AppSpecJSON, spec.AppSpecHash, spec.EvidenceJSON, spec.EvidenceHash,
		spec.ValidationJSON, spec.Status, spec.AIProvider, spec.AIModel)
	return scanDeploymentSpec(row)
}

func (p *Postgres) SupersedeOpenSpecs(ctx context.Context, projectID, keepID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := p.pool.Query(ctx, `
		UPDATE deployment_spec SET status='SUPERSEDED', updated_at=now()
		WHERE project_id=$1 AND id<>$2 AND status IN ('DRAFT','NEEDS_INPUT','PENDING_CONFIRM','CONFIRMED')
		RETURNING id`, projectID, keepID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []uuid.UUID{}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

const deployPlanColumns = `id, space_id, spec_id, plan_hash, app_spec_hash, image_digest, target_id,
	environment_name, namespace, ingress_host, manifest_yaml, manifest_hash, diff_yaml, expires_at, used_at,
	invalidated_at, invalidated_reason, confirmed_by, created_at`

const deployPlanColumnsQualified = `dp.id, dp.space_id, dp.spec_id, dp.plan_hash, dp.app_spec_hash,
	dp.image_digest, dp.target_id, dp.environment_name, dp.namespace, dp.ingress_host, dp.manifest_yaml,
	dp.manifest_hash, dp.diff_yaml, dp.expires_at, dp.used_at, dp.invalidated_at, dp.invalidated_reason,
	dp.confirmed_by, dp.created_at`

func scanDeployPlan(row pgx.Row) (model.DeployPlan, error) {
	var p model.DeployPlan
	err := row.Scan(&p.ID, &p.SpaceID, &p.SpecID, &p.PlanHash, &p.AppSpecHash, &p.ImageDigest, &p.TargetID,
		&p.Environment, &p.Namespace, &p.IngressHost, &p.ManifestYAML, &p.ManifestHash, &p.DiffYAML, &p.ExpiresAt,
		&p.UsedAt, &p.InvalidatedAt, &p.InvalidatedReason, &p.ConfirmedBy, &p.CreatedAt)
	if err != nil {
		return model.DeployPlan{}, mapErr(err)
	}
	return p, nil
}

func (p *Postgres) CreateDeployPlan(ctx context.Context, plan model.DeployPlan) (model.DeployPlan, error) {
	row := p.pool.QueryRow(ctx, `
		INSERT INTO deploy_plan (space_id, spec_id, plan_hash, app_spec_hash, image_digest, target_id,
			environment_name, namespace, ingress_host, manifest_yaml, manifest_hash, diff_yaml, expires_at, confirmed_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		RETURNING `+deployPlanColumns,
		plan.SpaceID, plan.SpecID, plan.PlanHash, plan.AppSpecHash, plan.ImageDigest, plan.TargetID,
		plan.Environment, plan.Namespace, plan.IngressHost, plan.ManifestYAML, plan.ManifestHash, plan.DiffYAML,
		plan.ExpiresAt, plan.ConfirmedBy)
	return scanDeployPlan(row)
}

func (p *Postgres) GetDeployPlanByHash(ctx context.Context, planHash string) (model.DeployPlan, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+deployPlanColumns+` FROM deploy_plan WHERE plan_hash=$1`, planHash)
	return scanDeployPlan(row)
}

func (p *Postgres) GetLatestPlanForProject(ctx context.Context, projectID, targetID uuid.UUID, namespace string) (model.DeployPlan, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+deployPlanColumnsQualified+`
		FROM deploy_plan dp JOIN deployment_spec ds ON ds.id = dp.spec_id
		WHERE ds.project_id=$1 AND dp.target_id=$2 AND dp.namespace=$3
		ORDER BY dp.created_at DESC LIMIT 1`, projectID, targetID, namespace)
	return scanDeployPlan(row)
}

func (p *Postgres) InvalidateOpenPlansForSpec(ctx context.Context, specID uuid.UUID, reason string) (int, error) {
	tag, err := p.pool.Exec(ctx, `
		UPDATE deploy_plan
		SET invalidated_at=now(), invalidated_reason=$2
		WHERE spec_id=$1 AND invalidated_at IS NULL AND used_at IS NULL`, specID, reason)
	if err != nil {
		return 0, mapErr(err)
	}
	return int(tag.RowsAffected()), nil
}

func (p *Postgres) ListPlanHosts(ctx context.Context, spaceID, targetID uuid.UUID, namespace string, excludeProjectID uuid.UUID) ([]string, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT DISTINCT dp.ingress_host
		FROM deploy_plan dp JOIN deployment_spec ds ON ds.id = dp.spec_id
		WHERE dp.space_id=$1 AND dp.target_id=$2 AND dp.namespace=$3
			AND dp.ingress_host <> '' AND dp.invalidated_at IS NULL AND ds.project_id <> $4
		ORDER BY dp.ingress_host`, spaceID, targetID, namespace, excludeProjectID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var host string
		if err := rows.Scan(&host); err != nil {
			return nil, err
		}
		out = append(out, host)
	}
	return out, rows.Err()
}

func (p *Postgres) GetImageArtifact(ctx context.Context, artifactID uuid.UUID) (model.ImageArtifact, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+imageArtifactColumns+` FROM image_artifact WHERE id=$1`, artifactID)
	return scanImageArtifact(row)
}

func (p *Postgres) LatestSucceededBuild(ctx context.Context, projectID uuid.UUID) (model.Build, error) {
	// PR/MR 预览构建不能成为主发布/定时发布窗口的最近成功构建。
	row := p.pool.QueryRow(ctx, `SELECT `+buildColumns+`
		FROM build WHERE project_id=$1 AND status='SUCCEEDED'
		  AND NOT EXISTS (SELECT 1 FROM project_preview pp WHERE pp.build_id = build.id)
		ORDER BY created_at DESC LIMIT 1`, projectID)
	return scanBuild(row)
}

// ---- M3：Deployment / DeploymentEvent ----

func (p *Postgres) UseDeployPlan(ctx context.Context, planID uuid.UUID) (bool, error) {
	tag, err := p.pool.Exec(ctx, `
		UPDATE deploy_plan SET used_at = now()
		WHERE id = $1 AND used_at IS NULL`, planID)
	if err != nil {
		return false, mapErr(err)
	}
	return tag.RowsAffected() == 1, nil
}

const deploymentColumns = `id, space_id, project_id, spec_id, plan_id, plan_hash, target_id,
	environment_name, namespace, app_name, revision, image_digest, status, error_code, error_detail,
	app_spec_json, manifest_yaml, health_result, log_ref, rollback_of, trigger_build_id,
	promoted_from_deployment_id, started_at, finished_at, created_at, updated_at`

func scanDeployment(row pgx.Row) (model.Deployment, error) {
	var d model.Deployment
	var appSpec, health []byte
	err := row.Scan(&d.ID, &d.SpaceID, &d.ProjectID, &d.SpecID, &d.PlanID, &d.PlanHash, &d.TargetID,
		&d.Environment, &d.Namespace, &d.AppName, &d.Revision, &d.ImageDigest, &d.Status, &d.ErrorCode, &d.ErrorDetail,
		&appSpec, &d.ManifestYAML, &health, &d.LogRef, &d.RollbackOf, &d.TriggerBuildID,
		&d.PromotedFrom, &d.StartedAt, &d.FinishedAt, &d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		return model.Deployment{}, mapErr(err)
	}
	d.AppSpecJSON = appSpec
	d.HealthResult = health
	return d, nil
}

func (p *Postgres) CreateDeployment(ctx context.Context, d model.Deployment) (model.Deployment, error) {
	if len(d.AppSpecJSON) == 0 {
		d.AppSpecJSON = json.RawMessage(`{}`)
	}
	if len(d.HealthResult) == 0 {
		d.HealthResult = json.RawMessage(`{}`)
	}
	row := p.pool.QueryRow(ctx, `
		INSERT INTO deployment (space_id, project_id, spec_id, plan_id, plan_hash, target_id,
			environment_name, namespace, app_name, revision, image_digest, status, error_code, error_detail,
			app_spec_json, manifest_yaml, health_result, log_ref, rollback_of, trigger_build_id,
			promoted_from_deployment_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21)
		RETURNING `+deploymentColumns,
		d.SpaceID, d.ProjectID, d.SpecID, d.PlanID, d.PlanHash, d.TargetID, d.Environment,
		d.Namespace, d.AppName, d.Revision, d.ImageDigest, d.Status, d.ErrorCode, d.ErrorDetail,
		d.AppSpecJSON, d.ManifestYAML, d.HealthResult, d.LogRef, d.RollbackOf, d.TriggerBuildID,
		d.PromotedFrom)
	return scanDeployment(row)
}

func (p *Postgres) GetDeployment(ctx context.Context, deploymentID uuid.UUID) (model.Deployment, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+deploymentColumns+` FROM deployment WHERE id = $1`, deploymentID)
	return scanDeployment(row)
}

// deployActiveWindow 内 QUEUED/DEPLOYING 的部署视为进行中；更早的残留记录不再阻塞新部署。
const deployActiveWindow = 30 * time.Minute

func deployLockKey(targetID uuid.UUID, namespace string) string {
	return "fast-cicd:deploy:" + targetID.String() + ":" + namespace
}

// CreateDeploymentFromPlan 在 (target_id, namespace) 的 advisory lock 内原子完成：
// 占用 deploy_plan、校验无进行中的部署、计算 revision、写入 deployment。
// 并发部署时返回 ErrDeployLocked / ErrDeployInProgress，由 API 映射为 409，避免 500。
func (p *Postgres) CreateDeploymentFromPlan(ctx context.Context, d model.Deployment) (model.Deployment, error) {
	if len(d.AppSpecJSON) == 0 {
		d.AppSpecJSON = json.RawMessage(`{}`)
	}
	if len(d.HealthResult) == 0 {
		d.HealthResult = json.RawMessage(`{}`)
	}

	conn, err := p.pool.Acquire(ctx)
	if err != nil {
		return model.Deployment{}, err
	}
	defer conn.Release()

	key := deployLockKey(d.TargetID, d.Namespace)
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, 0))`, key).Scan(&locked); err != nil {
		return model.Deployment{}, fmt.Errorf("获取部署锁: %w", err)
	}
	if !locked {
		return model.Deployment{}, store.ErrDeployLocked
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = conn.Exec(unlockCtx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, key)
	}()

	tx, err := conn.Begin(ctx)
	if err != nil {
		return model.Deployment{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE deploy_plan SET used_at = now()
		WHERE id = $1 AND used_at IS NULL AND invalidated_at IS NULL`, d.PlanID)
	if err != nil {
		return model.Deployment{}, mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return model.Deployment{}, store.ErrPlanAlreadyUsed
	}

	var active int
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM deployment
		WHERE target_id = $1 AND namespace = $2 AND app_name = $3
		  AND status IN ('QUEUED', 'DEPLOYING')
		  AND updated_at > now() - make_interval(secs => $4)`,
		d.TargetID, d.Namespace, d.AppName, int(deployActiveWindow.Seconds())).Scan(&active); err != nil {
		return model.Deployment{}, mapErr(err)
	}
	if active > 0 {
		return model.Deployment{}, store.ErrDeployInProgress
	}

	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(MAX(revision), 0) + 1 FROM deployment
		WHERE target_id = $1 AND namespace = $2 AND app_name = $3`,
		d.TargetID, d.Namespace, d.AppName).Scan(&d.Revision); err != nil {
		return model.Deployment{}, mapErr(err)
	}

	row := tx.QueryRow(ctx, `
		INSERT INTO deployment (space_id, project_id, spec_id, plan_id, plan_hash, target_id,
			environment_name, namespace, app_name, revision, image_digest, status, error_code, error_detail,
			app_spec_json, manifest_yaml, health_result, log_ref, rollback_of, trigger_build_id,
			promoted_from_deployment_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21)
		RETURNING `+deploymentColumns,
		d.SpaceID, d.ProjectID, d.SpecID, d.PlanID, d.PlanHash, d.TargetID, d.Environment,
		d.Namespace, d.AppName, d.Revision, d.ImageDigest, d.Status, d.ErrorCode, d.ErrorDetail,
		d.AppSpecJSON, d.ManifestYAML, d.HealthResult, d.LogRef, d.RollbackOf, d.TriggerBuildID,
		d.PromotedFrom)
	created, err := scanDeployment(row)
	if err != nil {
		return model.Deployment{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return model.Deployment{}, err
	}
	return created, nil
}

func (p *Postgres) ListDeploymentsByProject(ctx context.Context, projectID uuid.UUID, limit int) ([]model.Deployment, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := p.pool.Query(ctx, `SELECT `+deploymentColumns+`
		FROM deployment WHERE project_id = $1 ORDER BY created_at DESC LIMIT $2`, projectID, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.Deployment{}
	for rows.Next() {
		item, err := scanDeployment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (p *Postgres) NextRevision(ctx context.Context, targetID uuid.UUID, namespace, appName string) (int, error) {
	var revision int
	err := p.pool.QueryRow(ctx, `
		SELECT COALESCE(MAX(revision), 0) + 1 FROM deployment
		WHERE target_id = $1 AND namespace = $2 AND app_name = $3`, targetID, namespace, appName).Scan(&revision)
	return revision, mapErr(err)
}

func (p *Postgres) UpdateDeploymentStatus(ctx context.Context, deploymentID uuid.UUID, from, to, errorCode, errorDetail string, health json.RawMessage, started, finished bool) (model.Deployment, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE deployment
		SET status = $3,
			error_code = $4,
			error_detail = $5,
			health_result = COALESCE($6, health_result),
			started_at = CASE WHEN $7 THEN now() ELSE started_at END,
			finished_at = CASE WHEN $8 THEN now() ELSE finished_at END,
			lease_expires_at = CASE WHEN $8 THEN NULL ELSE lease_expires_at END,
			updated_at = now()
		WHERE id = $1 AND status = $2
		RETURNING `+deploymentColumns,
		deploymentID, from, to, errorCode, errorDetail, health, started, finished)
	return scanDeployment(row)
}

// StartDeploymentLease 标记当前控制面实例持有部署执行权；进程崩溃后租约自然过期。
func (p *Postgres) StartDeploymentLease(ctx context.Context, deploymentID uuid.UUID, owner string, lease time.Duration) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE deployment
		SET owner_id=$2, lease_expires_at=now() + make_interval(secs => $3), updated_at=now()
		WHERE id=$1 AND status='DEPLOYING'`, deploymentID, owner, int(lease.Seconds()))
	return mapErr(err)
}

// RenewDeploymentLease 续约；返回 false 表示执行权已丢失（被回收或改派）。
func (p *Postgres) RenewDeploymentLease(ctx context.Context, deploymentID uuid.UUID, owner string, lease time.Duration) (bool, error) {
	tag, err := p.pool.Exec(ctx, `
		UPDATE deployment
		SET lease_expires_at=now() + make_interval(secs => $3), updated_at=now()
		WHERE id=$1 AND owner_id=$2 AND status='DEPLOYING'`,
		deploymentID, owner, int(lease.Seconds()))
	if err != nil {
		return false, mapErr(err)
	}
	return tag.RowsAffected() > 0, nil
}

// RecoverExpiredDeployments 把租约过期的 DEPLOYING 收敛为可重试失败。
// 0012 会为升级前的 DEPLOYING 回填 2 分钟租约，因此空租约等同于“无人持有”，
// 可以立即回收；仍在执行的旧实例最多获得迁移时的短暂宽限。
func (p *Postgres) RecoverExpiredDeployments(ctx context.Context) (int64, error) {
	tag, err := p.pool.Exec(ctx, `
		UPDATE deployment
		SET status='FAILED', error_code='DEPLOY_INTERRUPTED',
			error_detail='部署执行租约已过期（控制面重启或实例失联），请重新部署',
			finished_at=now(), lease_expires_at=NULL, owner_id='', updated_at=now()
		WHERE status='DEPLOYING'
		  AND (lease_expires_at IS NULL OR lease_expires_at < now())`)
	if err != nil {
		return 0, mapErr(err)
	}
	return tag.RowsAffected(), nil
}

func (p *Postgres) LatestSuccessfulDeployment(ctx context.Context, targetID uuid.UUID, namespace, appName string, beforeRevision int) (model.Deployment, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+deploymentColumns+`
		FROM deployment
		WHERE target_id = $1 AND namespace = $2 AND app_name = $3
			AND status = 'SUCCEEDED' AND revision < $4
		ORDER BY revision DESC LIMIT 1`, targetID, namespace, appName, beforeRevision)
	return scanDeployment(row)
}

func (p *Postgres) ListSuccessfulDeploymentsBefore(ctx context.Context, targetID uuid.UUID, namespace, appName string, beforeRevision, limit int) ([]model.Deployment, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := p.pool.Query(ctx, `SELECT `+deploymentColumns+`
		FROM deployment
		WHERE target_id = $1 AND namespace = $2 AND app_name = $3
			AND status = 'SUCCEEDED' AND revision < $4
		ORDER BY revision DESC LIMIT $5`, targetID, namespace, appName, beforeRevision, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.Deployment{}
	for rows.Next() {
		item, err := scanDeployment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (p *Postgres) LatestSuccessfulDeploymentByEnvironment(ctx context.Context, projectID uuid.UUID, environment string, targetID uuid.UUID) (model.Deployment, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+deploymentColumns+`
		FROM deployment
		WHERE project_id = $1 AND status = 'SUCCEEDED'
			AND (environment_name = $2 OR (environment_name = '' AND target_id = $3))
		ORDER BY created_at DESC LIMIT 1`, projectID, environment, targetID)
	return scanDeployment(row)
}

// ClaimAutoPromotion 原子抢占成功部署的自动晋级触发权。
func (p *Postgres) ClaimAutoPromotion(ctx context.Context, deploymentID uuid.UUID) (bool, error) {
	tag, err := p.pool.Exec(ctx, `
		UPDATE deployment SET auto_promote_claimed_at = now(), updated_at = now()
		WHERE id = $1 AND status = 'SUCCEEDED' AND auto_promote_claimed_at IS NULL`, deploymentID)
	if err != nil {
		return false, mapErr(err)
	}
	return tag.RowsAffected() == 1, nil
}

func (p *Postgres) AppendDeploymentEvent(ctx context.Context, event model.DeploymentEvent) (model.DeploymentEvent, error) {
	row := p.pool.QueryRow(ctx, `
		INSERT INTO deployment_event (deployment_id, phase, message)
		VALUES ($1, $2, $3)
		RETURNING id, deployment_id, phase, message, created_at`,
		event.DeploymentID, event.Phase, event.Message)
	var out model.DeploymentEvent
	err := row.Scan(&out.ID, &out.DeploymentID, &out.Phase, &out.Message, &out.CreatedAt)
	return out, mapErr(err)
}

// ---- P1-lite：system_upgrade ----

const systemUpgradeColumns = `id, scope, namespace, deployment_name, from_image, to_image,
	from_digest, to_digest, plan_hash, status, phase, job_name, backup_ref, migration_ack,
	error_code, error_detail, rollback_of, requested_by, approved_by, expires_at, used_at,
	started_at, finished_at, created_at, updated_at`

func scanSystemUpgrade(row pgx.Row) (model.SystemUpgrade, error) {
	var u model.SystemUpgrade
	err := row.Scan(&u.ID, &u.Scope, &u.Namespace, &u.DeploymentName, &u.FromImage, &u.ToImage,
		&u.FromDigest, &u.ToDigest, &u.PlanHash, &u.Status, &u.Phase, &u.JobName, &u.BackupRef,
		&u.MigrationAck, &u.ErrorCode, &u.ErrorDetail, &u.RollbackOf, &u.RequestedBy, &u.ApprovedBy,
		&u.ExpiresAt, &u.UsedAt, &u.StartedAt, &u.FinishedAt, &u.CreatedAt, &u.UpdatedAt)
	if err != nil {
		return model.SystemUpgrade{}, mapErr(err)
	}
	return u, nil
}

func (p *Postgres) CreateSystemUpgrade(ctx context.Context, u model.SystemUpgrade) (model.SystemUpgrade, error) {
	if u.Scope == "" {
		u.Scope = model.UpgradeScopeImageOnly
	}
	if u.Status == "" {
		u.Status = model.UpgradePendingConfirm
	}
	if u.CreatedAt.IsZero() {
		u.CreatedAt = time.Now().UTC()
	}
	row := p.pool.QueryRow(ctx, `
		INSERT INTO system_upgrade (id, scope, namespace, deployment_name, from_image, to_image,
			from_digest, to_digest, plan_hash, status, phase, job_name, backup_ref, migration_ack,
			error_code, error_detail, rollback_of, requested_by, approved_by, expires_at, used_at,
			started_at, finished_at, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24)
		RETURNING `+systemUpgradeColumns,
		u.ID, u.Scope, u.Namespace, u.DeploymentName, u.FromImage, u.ToImage, u.FromDigest,
		u.ToDigest, u.PlanHash, u.Status, u.Phase, u.JobName, u.BackupRef, u.MigrationAck,
		u.ErrorCode, u.ErrorDetail, u.RollbackOf, u.RequestedBy, u.ApprovedBy, u.ExpiresAt,
		u.UsedAt, u.StartedAt, u.FinishedAt, u.CreatedAt)
	return scanSystemUpgrade(row)
}

func (p *Postgres) GetSystemUpgrade(ctx context.Context, id uuid.UUID) (model.SystemUpgrade, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+systemUpgradeColumns+` FROM system_upgrade WHERE id=$1`, id)
	return scanSystemUpgrade(row)
}

func (p *Postgres) GetSystemUpgradeByHash(ctx context.Context, planHash string) (model.SystemUpgrade, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+systemUpgradeColumns+` FROM system_upgrade WHERE plan_hash=$1`, planHash)
	return scanSystemUpgrade(row)
}

func (p *Postgres) GetActiveSystemUpgrade(ctx context.Context, namespace, deployment string) (model.SystemUpgrade, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+systemUpgradeColumns+`
		FROM system_upgrade
		WHERE namespace=$1 AND deployment_name=$2 AND status IN ('APPROVED','RUNNING')
		ORDER BY created_at DESC LIMIT 1`, namespace, deployment)
	return scanSystemUpgrade(row)
}

func (p *Postgres) ListSystemUpgrades(ctx context.Context, limit int) ([]model.SystemUpgrade, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := p.pool.Query(ctx, `SELECT `+systemUpgradeColumns+`
		FROM system_upgrade ORDER BY created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.SystemUpgrade{}
	for rows.Next() {
		item, err := scanSystemUpgrade(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (p *Postgres) ListOpenSystemUpgrades(ctx context.Context) ([]model.SystemUpgrade, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+systemUpgradeColumns+`
		FROM system_upgrade WHERE status IN ('APPROVED','RUNNING') ORDER BY created_at`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.SystemUpgrade{}
	for rows.Next() {
		item, err := scanSystemUpgrade(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (p *Postgres) SupersedePendingSystemUpgrades(ctx context.Context, namespace, deployment string) (int, error) {
	tag, err := p.pool.Exec(ctx, `
		UPDATE system_upgrade SET status='SUPERSEDED', finished_at=now(), updated_at=now()
		WHERE namespace=$1 AND deployment_name=$2 AND status='PENDING_CONFIRM'`, namespace, deployment)
	if err != nil {
		return 0, mapErr(err)
	}
	return int(tag.RowsAffected()), nil
}

func (p *Postgres) ConfirmSystemUpgrade(ctx context.Context, id uuid.UUID, planHash, jobName, backupRef string, acknowledged bool, approvedBy uuid.UUID) (model.SystemUpgrade, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE system_upgrade
		SET status='APPROVED', job_name=$3, backup_ref=$4, migration_ack=$5,
			approved_by=$6, used_at=now(), updated_at=now()
		WHERE id=$1 AND status='PENDING_CONFIRM' AND plan_hash=$2
		RETURNING `+systemUpgradeColumns, id, planHash, jobName, backupRef, acknowledged, approvedBy)
	return scanSystemUpgrade(row)
}

func (p *Postgres) TransitionSystemUpgrade(ctx context.Context, id uuid.UUID, from, to, phase, errorCode, errorDetail string, started, finished bool) (model.SystemUpgrade, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE system_upgrade
		SET status=$3, phase=$4, error_code=$5, error_detail=$6,
			started_at = CASE WHEN $7 THEN now() ELSE started_at END,
			finished_at = CASE WHEN $8 THEN now() ELSE finished_at END,
			updated_at = now()
		WHERE id=$1 AND status=$2
		RETURNING `+systemUpgradeColumns, id, from, to, phase, errorCode, errorDetail, started, finished)
	return scanSystemUpgrade(row)
}

func (p *Postgres) AbortSystemUpgrade(ctx context.Context, id uuid.UUID) (model.SystemUpgrade, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE system_upgrade
		SET status='ABORTED', finished_at=now(), updated_at=now()
		WHERE id=$1 AND status IN ('PENDING_CONFIRM','APPROVED')
		RETURNING `+systemUpgradeColumns, id)
	return scanSystemUpgrade(row)
}

func (p *Postgres) ListDeploymentEvents(ctx context.Context, deploymentID uuid.UUID, afterID int64, limit int) ([]model.DeploymentEvent, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := p.pool.Query(ctx, `
		SELECT id, deployment_id, phase, message, created_at
		FROM deployment_event WHERE deployment_id = $1 AND id > $2
		ORDER BY id LIMIT $3`, deploymentID, afterID, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.DeploymentEvent{}
	for rows.Next() {
		var event model.DeploymentEvent
		if err := rows.Scan(&event.ID, &event.DeploymentID, &event.Phase, &event.Message, &event.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, event)
	}
	return out, rows.Err()
}

const autoDeployAttemptColumns = `id, space_id, project_id, build_id, ref, status, reason_code, reason,
	deployment_id, created_at, updated_at`

func scanAutoDeployAttempt(row pgx.Row) (model.AutoDeployAttempt, error) {
	var a model.AutoDeployAttempt
	err := row.Scan(&a.ID, &a.SpaceID, &a.ProjectID, &a.BuildID, &a.Ref, &a.Status, &a.ReasonCode,
		&a.Reason, &a.DeploymentID, &a.CreatedAt, &a.UpdatedAt)
	return a, mapErr(err)
}

func (p *Postgres) CreateAutoDeployAttempt(ctx context.Context, a model.AutoDeployAttempt) (model.AutoDeployAttempt, error) {
	row := p.pool.QueryRow(ctx, `
		INSERT INTO auto_deploy_attempt (id, space_id, project_id, build_id, ref, status, reason_code, reason, deployment_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		RETURNING `+autoDeployAttemptColumns,
		a.ID, a.SpaceID, a.ProjectID, a.BuildID, a.Ref, a.Status, a.ReasonCode, a.Reason, a.DeploymentID)
	return scanAutoDeployAttempt(row)
}

func (p *Postgres) UpdateAutoDeployAttempt(ctx context.Context, id uuid.UUID, status, reasonCode, reason string, deploymentID *uuid.UUID) (model.AutoDeployAttempt, error) {
	row := p.pool.QueryRow(ctx, `
		UPDATE auto_deploy_attempt
		SET status=$2, reason_code=$3, reason=$4, deployment_id=COALESCE($5, deployment_id), updated_at=now()
		WHERE id=$1
		RETURNING `+autoDeployAttemptColumns,
		id, status, reasonCode, reason, deploymentID)
	return scanAutoDeployAttempt(row)
}

func (p *Postgres) GetAutoDeployAttemptByBuild(ctx context.Context, buildID uuid.UUID) (model.AutoDeployAttempt, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+autoDeployAttemptColumns+` FROM auto_deploy_attempt WHERE build_id=$1`, buildID)
	return scanAutoDeployAttempt(row)
}

const notificationChannelColumns = `id, space_id, project_id, kind, name, target, secret_enc, events, enabled,
	last_status, last_error, last_sent_at, created_by, created_at, updated_at`

func scanNotificationChannel(row pgx.Row) (model.NotificationChannel, error) {
	var ch model.NotificationChannel
	err := row.Scan(&ch.ID, &ch.SpaceID, &ch.ProjectID, &ch.Kind, &ch.Name, &ch.Target, &ch.SecretEnc,
		&ch.Events, &ch.Enabled, &ch.LastStatus, &ch.LastError, &ch.LastSentAt, &ch.CreatedBy,
		&ch.CreatedAt, &ch.UpdatedAt)
	if err != nil {
		return model.NotificationChannel{}, mapErr(err)
	}
	ch.HasSecret = ch.SecretEnc != ""
	if ch.Events == nil {
		ch.Events = []string{}
	}
	return ch, nil
}

func (p *Postgres) CreateNotificationChannel(ctx context.Context, ch model.NotificationChannel) (model.NotificationChannel, error) {
	events := ch.Events
	if events == nil {
		events = []string{}
	}
	row := p.pool.QueryRow(ctx, `
		INSERT INTO notification_channel (id, space_id, project_id, kind, name, target, secret_enc, events, enabled, created_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		RETURNING `+notificationChannelColumns,
		ch.ID, ch.SpaceID, ch.ProjectID, ch.Kind, ch.Name, ch.Target, ch.SecretEnc, events, ch.Enabled, ch.CreatedBy)
	return scanNotificationChannel(row)
}

func (p *Postgres) UpdateNotificationChannel(ctx context.Context, ch model.NotificationChannel) (model.NotificationChannel, error) {
	events := ch.Events
	if events == nil {
		events = []string{}
	}
	row := p.pool.QueryRow(ctx, `
		UPDATE notification_channel
		SET kind=$3, name=$4, target=$5, secret_enc=$6, events=$7, enabled=$8, updated_at=now()
		WHERE id=$1 AND space_id=$2
		RETURNING `+notificationChannelColumns,
		ch.ID, ch.SpaceID, ch.Kind, ch.Name, ch.Target, ch.SecretEnc, events, ch.Enabled)
	return scanNotificationChannel(row)
}

func (p *Postgres) DeleteNotificationChannel(ctx context.Context, spaceID, channelID uuid.UUID) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM notification_channel WHERE id=$1 AND space_id=$2`, channelID, spaceID)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (p *Postgres) GetNotificationChannel(ctx context.Context, spaceID, channelID uuid.UUID) (model.NotificationChannel, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+notificationChannelColumns+` FROM notification_channel WHERE id=$1 AND space_id=$2`,
		channelID, spaceID)
	return scanNotificationChannel(row)
}

func (p *Postgres) ListNotificationChannels(ctx context.Context, spaceID uuid.UUID, projectID *uuid.UUID) ([]model.NotificationChannel, error) {
	query := `SELECT ` + notificationChannelColumns + ` FROM notification_channel WHERE space_id=$1`
	args := []any{spaceID}
	if projectID == nil {
		query += ` AND project_id IS NULL`
	} else {
		query += ` AND (project_id IS NULL OR project_id=$2)`
		args = append(args, *projectID)
	}
	query += ` ORDER BY project_id NULLS FIRST, created_at ASC`
	rows, err := p.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []model.NotificationChannel{}
	for rows.Next() {
		ch, err := scanNotificationChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ch)
	}
	return out, rows.Err()
}

func (p *Postgres) UpdateNotificationChannelResult(ctx context.Context, channelID uuid.UUID, status, message string) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE notification_channel
		SET last_status=$2, last_error=$3, last_sent_at=now(), updated_at=now()
		WHERE id=$1`, channelID, status, truncateText(message, 500))
	return mapErr(err)
}

func truncateText(text string, max int) string {
	if max <= 0 || len(text) <= max {
		return text
	}
	return text[:max]
}
