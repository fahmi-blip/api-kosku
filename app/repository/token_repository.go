package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"kosku-api/app/model"
)

type TokenRepository interface {
	WithTx(tx DBTX) TokenRepository
	Create(ctx context.Context, token *model.RefreshToken) error
	FindByHash(ctx context.Context, hash string) (*model.RefreshToken, error)
	FindByHashForUpdate(ctx context.Context, hash string) (*model.RefreshToken, error)
	RevokeByID(ctx context.Context, id uint) (bool, error)
	RevokeAllByUser(ctx context.Context, userID uint) error
}

var (
	ErrRefreshTokenNotFound = errors.New("refresh token tidak ditemukan")
	ErrRefreshTokenExpired  = errors.New("refresh token kedaluwarsa")
	ErrRefreshTokenReused   = errors.New("refresh token sudah digunakan")
)

type tokenPostgresRepository struct {
	db DBTX
}

const tokenColumns = "id, user_id, token_hash, expires_at, revoked_at, created_at"

func NewTokenRepository(db DBTX) TokenRepository {
	return &tokenPostgresRepository{db: db}
}

func (r *tokenPostgresRepository) WithTx(tx DBTX) TokenRepository {
	return &tokenPostgresRepository{db: tx}
}

func scanToken(row pgx.Row) (*model.RefreshToken, error) {
	var t model.RefreshToken
	err := row.Scan(
		&t.ID,
		&t.UserID,
		&t.TokenHash,
		&t.ExpiresAt,
		&t.RevokedAt,
		&t.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (r *tokenPostgresRepository) Create(ctx context.Context, token *model.RefreshToken) error {
	query := `
		INSERT INTO refresh_tokens (user_id, token_hash, expires_at)
		VALUES ($1, $2, $3)
		RETURNING id, created_at
	`
	err := r.db.QueryRow(
		ctx,
		query,
		token.UserID,
		token.TokenHash,
		token.ExpiresAt,
	).Scan(&token.ID, &token.CreatedAt)
	if err != nil {
		return fmt.Errorf("menyimpan refresh token: %w", err)
	}
	return nil
}

func (r *tokenPostgresRepository) FindByHash(ctx context.Context, hash string) (*model.RefreshToken, error) {
	query := "SELECT " + tokenColumns + " FROM refresh_tokens WHERE token_hash = $1"
	t, err := scanToken(r.db.QueryRow(ctx, query, hash))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("mengambil refresh token: %w", err)
	}
	return t, nil
}

func (r *tokenPostgresRepository) FindByHashForUpdate(ctx context.Context, hash string) (*model.RefreshToken, error) {
	query := "SELECT " + tokenColumns + " FROM refresh_tokens WHERE token_hash = $1 FOR UPDATE"
	t, err := scanToken(r.db.QueryRow(ctx, query, hash))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("mengunci refresh token: %w", err)
	}
	return t, nil
}

func (r *tokenPostgresRepository) RevokeByID(ctx context.Context, id uint) (bool, error) {
	tag, err := r.db.Exec(
		ctx,
		"UPDATE refresh_tokens SET revoked_at = NOW() WHERE id = $1 AND revoked_at IS NULL",
		id,
	)
	if err != nil {
		return false, fmt.Errorf("mencabut refresh token lama: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (r *tokenPostgresRepository) RevokeAllByUser(ctx context.Context, userID uint) error {
	query := `
		UPDATE refresh_tokens
		SET revoked_at = NOW()
		WHERE user_id = $1 AND revoked_at IS NULL
	`
	_, err := r.db.Exec(ctx, query, userID)
	if err != nil {
		return fmt.Errorf("mencabut seluruh refresh token user: %w", err)
	}
	return nil
}
