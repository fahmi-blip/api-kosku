package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"kosku-api/app/model"
)

/* ------------------------------------------------------------------ */
/*  Contract                                                          */
/* ------------------------------------------------------------------ */

type TokenRepository interface {
	Create(ctx context.Context, token *model.RefreshToken) error
	FindByHash(ctx context.Context, hash string) (*model.RefreshToken, error)
	RevokeAllByUser(ctx context.Context, userID uint) error
	Rotate(ctx context.Context, oldHash string, replacement *model.RefreshToken) error
}

var (
	ErrRefreshTokenNotFound = errors.New("refresh token tidak ditemukan")
	ErrRefreshTokenExpired  = errors.New("refresh token kedaluwarsa")
	ErrRefreshTokenReused   = errors.New("refresh token sudah digunakan")
)

/* ------------------------------------------------------------------ */
/*  Implementation                                                    */
/* ------------------------------------------------------------------ */

type tokenPostgresRepository struct {
	pool *pgxpool.Pool
}

const tokenColumns = "id, user_id, token_hash, expires_at, revoked_at, created_at"

func NewTokenRepository(pool *pgxpool.Pool) TokenRepository {
	return &tokenPostgresRepository{pool: pool}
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
	err := r.pool.QueryRow(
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
	t, err := scanToken(r.pool.QueryRow(ctx, query, hash))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("mengambil refresh token: %w", err)
	}
	return t, nil
}

func (r *tokenPostgresRepository) RevokeAllByUser(ctx context.Context, userID uint) error {
	query := `
		UPDATE refresh_tokens
		SET revoked_at = NOW()
		WHERE user_id = $1 AND revoked_at IS NULL
	`
	_, err := r.pool.Exec(ctx, query, userID)
	if err != nil {
		return fmt.Errorf("mencabut seluruh refresh token user: %w", err)
	}
	return nil
}

func (r *tokenPostgresRepository) Rotate(ctx context.Context, oldHash string, replacement *model.RefreshToken) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("memulai rotasi refresh token: %w", err)
	}
	defer tx.Rollback(ctx)

	var userID uint
	err = tx.QueryRow(ctx, "SELECT user_id FROM refresh_tokens WHERE token_hash = $1", oldHash).Scan(&userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRefreshTokenNotFound
		}
		return fmt.Errorf("mencari pemilik refresh token: %w", err)
	}

	var lockedUserID uint
	err = tx.QueryRow(ctx, "SELECT id FROM users WHERE id = $1 FOR UPDATE", userID).Scan(&lockedUserID)
	if err != nil {
		return fmt.Errorf("mengunci pemilik refresh token: %w", err)
	}

	stored, err := scanToken(tx.QueryRow(
		ctx,
		"SELECT "+tokenColumns+" FROM refresh_tokens WHERE token_hash = $1 FOR UPDATE",
		oldHash,
	))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRefreshTokenNotFound
		}
		return fmt.Errorf("mengunci refresh token: %w", err)
	}

	if stored.RevokedAt != nil {
		if _, err := tx.Exec(
			ctx,
			"UPDATE refresh_tokens SET revoked_at = NOW() WHERE user_id = $1 AND revoked_at IS NULL",
			stored.UserID,
		); err != nil {
			return fmt.Errorf("mencabut sesi setelah penggunaan ulang refresh token: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("menyimpan pencabutan sesi: %w", err)
		}
		return ErrRefreshTokenReused
	}

	if !stored.ExpiresAt.After(time.Now()) {
		return ErrRefreshTokenExpired
	}

	if replacement.UserID != 0 && replacement.UserID != stored.UserID {
		return errors.New("pengguna refresh token pengganti tidak cocok")
	}

	tag, err := tx.Exec(
		ctx,
		"UPDATE refresh_tokens SET revoked_at = NOW() WHERE id = $1 AND revoked_at IS NULL",
		stored.ID,
	)
	if err != nil {
		return fmt.Errorf("mencabut refresh token lama: %w", err)
	}
	if tag.RowsAffected() != 1 {
		if _, err := tx.Exec(
			ctx,
			"UPDATE refresh_tokens SET revoked_at = NOW() WHERE user_id = $1 AND revoked_at IS NULL",
			stored.UserID,
		); err != nil {
			return fmt.Errorf("mencabut sesi setelah penggunaan ulang refresh token: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("menyimpan pencabutan sesi: %w", err)
		}
		return ErrRefreshTokenReused
	}

	replacement.UserID = stored.UserID
	err = tx.QueryRow(
		ctx,
		`INSERT INTO refresh_tokens (user_id, token_hash, expires_at)
		 VALUES ($1, $2, $3)
		 RETURNING id, created_at`,
		replacement.UserID,
		replacement.TokenHash,
		replacement.ExpiresAt,
	).Scan(&replacement.ID, &replacement.CreatedAt)
	if err != nil {
		return fmt.Errorf("menyimpan refresh token pengganti: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("menyelesaikan rotasi refresh token: %w", err)
	}
	return nil
}
