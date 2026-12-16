package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"kosku-api/app/model"
)

var (
	ErrRoomNotFound        = errors.New("kamar tidak ditemukan")
	ErrRoomUnavailable     = errors.New("kamar tidak tersedia")
	ErrRoomOccupied        = errors.New("kamar berstatus occupied tidak boleh dihapus")
	ErrRoomCodeExists      = errors.New("kode kamar sudah digunakan")
	ErrRoomVersionConflict = errors.New("data kamar sudah diubah pihak lain")
	ErrRoomHasRentals      = errors.New("kamar memiliki riwayat sewa sehingga tidak dapat dihapus")
)

type RoomRepository interface {
	WithTx(tx DBTX) RoomRepository
	FindAll(ctx context.Context) ([]model.Room, error)
	FindAvailable(ctx context.Context) ([]model.Room, error)
	FindByID(ctx context.Context, id uint) (*model.Room, error)
	LockByID(ctx context.Context, id uint) (*model.Room, error)
	FindByCode(ctx context.Context, code string) (*model.Room, error)
	Create(ctx context.Context, room *model.Room) error
	Update(ctx context.Context, room *model.Room) error
	OccupyIfAvailable(ctx context.Context, id uint) (*model.Room, error)
	Delete(ctx context.Context, id uint) error
	DeleteIfNotOccupied(ctx context.Context, id uint) error
	UpdateStatus(ctx context.Context, id uint, status string) error
}

type roomPostgresRepository struct {
	db DBTX
}

const roomColumns = "id, code, name, price_per_month, COALESCE(facilities, ''), status, version, created_at"

func NewRoomRepository(db DBTX) RoomRepository {
	return &roomPostgresRepository{db: db}
}

func (r *roomPostgresRepository) WithTx(tx DBTX) RoomRepository {
	return &roomPostgresRepository{db: tx}
}

func scanRoom(row pgx.Row) (*model.Room, error) {
	var r model.Room
	err := row.Scan(
		&r.ID,
		&r.Code,
		&r.Name,
		&r.PricePerMonth,
		&r.Facilities,
		&r.Status,
		&r.Version,
		&r.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (r *roomPostgresRepository) collectRooms(rows pgx.Rows, err error) ([]model.Room, error) {
	if err != nil {
		return nil, fmt.Errorf("mengambil daftar kamar: %w", err)
	}
	defer rows.Close()

	result := []model.Room{}
	for rows.Next() {
		room, err := scanRoom(rows)
		if err != nil {
			return nil, fmt.Errorf("membaca row kamar: %w", err)
		}
		result = append(result, *room)
	}
	return result, rows.Err()
}

func (r *roomPostgresRepository) FindAll(ctx context.Context) ([]model.Room, error) {
	return r.collectRooms(r.db.Query(ctx, "SELECT "+roomColumns+" FROM rooms ORDER BY id DESC"))
}

func (r *roomPostgresRepository) FindAvailable(ctx context.Context) ([]model.Room, error) {
	return r.collectRooms(r.db.Query(ctx, "SELECT "+roomColumns+" FROM rooms WHERE status = $1 ORDER BY id DESC", model.RoomAvailable))
}

func (r *roomPostgresRepository) FindByID(ctx context.Context, id uint) (*model.Room, error) {
	query := "SELECT " + roomColumns + " FROM rooms WHERE id = $1"
	room, err := scanRoom(r.db.QueryRow(ctx, query, id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRoomNotFound
		}
		return nil, fmt.Errorf("mengambil kamar: %w", err)
	}
	return room, nil
}

func (r *roomPostgresRepository) LockByID(ctx context.Context, id uint) (*model.Room, error) {
	query := "SELECT " + roomColumns + " FROM rooms WHERE id = $1 FOR UPDATE"
	room, err := scanRoom(r.db.QueryRow(ctx, query, id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRoomNotFound
		}
		return nil, fmt.Errorf("mengunci kamar: %w", err)
	}
	return room, nil
}

func (r *roomPostgresRepository) FindByCode(ctx context.Context, code string) (*model.Room, error) {
	query := "SELECT " + roomColumns + " FROM rooms WHERE code = $1"
	room, err := scanRoom(r.db.QueryRow(ctx, query, code))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("mengambil kamar berdasarkan kode: %w", err)
	}
	return room, nil
}

func (r *roomPostgresRepository) Create(ctx context.Context, room *model.Room) error {
	query := `
		INSERT INTO rooms (code, name, price_per_month, facilities, status)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, version, created_at
	`
	err := r.db.QueryRow(
		ctx,
		query,
		room.Code,
		room.Name,
		room.PricePerMonth,
		room.Facilities,
		room.Status,
	).Scan(&room.ID, &room.Version, &room.CreatedAt)
	if err != nil {
		if pgErrorCode(err) == codeUniqueViolation {
			return ErrRoomCodeExists
		}
		return fmt.Errorf("menyimpan kamar: %w", err)
	}
	return nil
}

// Update menerapkan optimistic locking menggunakan kolom version.
// Perubahan hanya diterima bila version di database masih sama dengan yang dikirim client.
func (r *roomPostgresRepository) Update(ctx context.Context, room *model.Room) error {
	query := `
		UPDATE rooms
		SET code = $1, name = $2, price_per_month = $3, facilities = $4, status = $5, version = version + 1
		WHERE id = $6 AND version = $7
		RETURNING ` + roomColumns

	updated, err := scanRoom(r.db.QueryRow(
		ctx,
		query,
		room.Code,
		room.Name,
		room.PricePerMonth,
		room.Facilities,
		room.Status,
		room.ID,
		room.Version,
	))
	if err == nil {
		*room = *updated
		return nil
	}
	if pgErrorCode(err) == codeUniqueViolation {
		return ErrRoomCodeExists
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("memperbarui kamar: %w", err)
	}

	if _, findErr := r.FindByID(ctx, room.ID); findErr != nil {
		return findErr
	}
	return ErrRoomVersionConflict
}

// OccupyIfAvailable mengubah status kamar ke occupied secara atomik hanya jika masih available.
func (r *roomPostgresRepository) OccupyIfAvailable(ctx context.Context, id uint) (*model.Room, error) {
	query := `
		UPDATE rooms
		SET status = $1, version = version + 1
		WHERE id = $2 AND status = $3
		RETURNING ` + roomColumns

	updated, err := scanRoom(r.db.QueryRow(ctx, query, model.RoomOccupied, id, model.RoomAvailable))
	if err == nil {
		return updated, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("memperbarui status kamar: %w", err)
	}

	if _, findErr := r.FindByID(ctx, id); findErr != nil {
		return nil, findErr
	}
	return nil, ErrRoomUnavailable
}

func (r *roomPostgresRepository) Delete(ctx context.Context, id uint) error {
	query := "DELETE FROM rooms WHERE id = $1"
	tag, err := r.db.Exec(ctx, query, id)
	if err != nil {
		if pgErrorCode(err) == codeForeignKeyViolation {
			return ErrRoomHasRentals
		}
		return fmt.Errorf("menghapus kamar: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrRoomNotFound
	}
	return nil
}

// DeleteIfNotOccupied menghapus kamar secara atomik hanya bila statusnya bukan occupied.
func (r *roomPostgresRepository) DeleteIfNotOccupied(ctx context.Context, id uint) error {
	tag, err := r.db.Exec(
		ctx,
		"DELETE FROM rooms WHERE id = $1 AND status <> $2",
		id,
		model.RoomOccupied,
	)
	if err != nil {
		if pgErrorCode(err) == codeForeignKeyViolation {
			return ErrRoomHasRentals
		}
		return fmt.Errorf("menghapus kamar: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return nil
	}

	if _, findErr := r.FindByID(ctx, id); findErr != nil {
		return findErr
	}
	return ErrRoomOccupied
}

func (r *roomPostgresRepository) UpdateStatus(ctx context.Context, id uint, status string) error {
	query := "UPDATE rooms SET status = $1, version = version + 1 WHERE id = $2"
	tag, err := r.db.Exec(ctx, query, status, id)
	if err != nil {
		return fmt.Errorf("memperbarui status kamar: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrRoomNotFound
	}
	return nil
}
