package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"kosku-api/app/model"
)

var (
	ErrRentalNotFound         = errors.New("pengajuan sewa tidak ditemukan")
	ErrPendingRentalLimit     = errors.New("batas pengajuan pending tercapai")
	ErrDuplicatePendingRental = errors.New("pengajuan pending sudah ada")
	ErrApprovedRentalExists   = errors.New("kamar sudah memiliki sewa approved")
	ErrRentalNoLongerPending  = errors.New("pengajuan tidak lagi berstatus pending")
	ErrRentalNotCancellable   = errors.New("sewa tidak berstatus pending")
)

type RentalRepository interface {
	WithTx(tx DBTX) RentalRepository
	CountPendingByUser(ctx context.Context, userID uint) (int, error)
	Create(ctx context.Context, rental *model.Rental) error
	CreateLog(ctx context.Context, logEntry *model.RentalStatusLog) error
	FindByID(ctx context.Context, id uint) (*model.Rental, error)
	FindByIDForUpdate(ctx context.Context, id uint) (*model.Rental, error)
	FindAll(ctx context.Context) ([]model.Rental, error)
	FindByUserID(ctx context.Context, userID uint) ([]model.Rental, error)
	FindLogsByRentalID(ctx context.Context, rentalID uint) ([]model.RentalStatusLog, error)
	ExistsApprovedByRoom(ctx context.Context, roomID uint) (bool, error)
	ExistsPendingByUserAndRoom(ctx context.Context, userID, roomID uint) (bool, error)
	TransitionStatus(ctx context.Context, id uint, fromStatus, toStatus string) error
}

type rentalPostgresRepository struct {
	db DBTX
}

func NewRentalRepository(db DBTX) RentalRepository {
	return &rentalPostgresRepository{db: db}
}

func (r *rentalPostgresRepository) WithTx(tx DBTX) RentalRepository {
	return &rentalPostgresRepository{db: tx}
}

const rentalJoinSelect = `
	SELECT 
		r.id, r.user_id, r.room_id, r.start_date, r.duration_months, r.status, r.created_at,
		u.id, u.name, u.email, COALESCE(u.phone, ''), u.role,
		rm.id, rm.code, rm.name, rm.price_per_month, COALESCE(rm.facilities, ''), rm.status, rm.version, rm.created_at
	FROM rentals r
	JOIN users u ON u.id = r.user_id
	JOIN rooms rm ON rm.id = r.room_id
`

func scanRentalWithJoin(row pgx.Row) (*model.Rental, error) {
	var r model.Rental
	var u model.User
	var rm model.Room
	err := row.Scan(
		&r.ID,
		&r.UserID,
		&r.RoomID,
		&r.StartDate,
		&r.DurationMonths,
		&r.Status,
		&r.CreatedAt,
		&u.ID,
		&u.Name,
		&u.Email,
		&u.Phone,
		&u.Role,
		&rm.ID,
		&rm.Code,
		&rm.Name,
		&rm.PricePerMonth,
		&rm.Facilities,
		&rm.Status,
		&rm.Version,
		&rm.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	r.User = u
	r.Room = rm
	return &r, nil
}

func (r *rentalPostgresRepository) collectRentals(rows pgx.Rows, err error) ([]model.Rental, error) {
	if err != nil {
		return nil, fmt.Errorf("mengambil daftar sewa: %w", err)
	}
	defer rows.Close()

	result := []model.Rental{}
	for rows.Next() {
		rental, err := scanRentalWithJoin(rows)
		if err != nil {
			return nil, fmt.Errorf("membaca row sewa: %w", err)
		}
		result = append(result, *rental)
	}
	return result, rows.Err()
}

func (r *rentalPostgresRepository) CountPendingByUser(ctx context.Context, userID uint) (int, error) {
	var pendingCount int
	err := r.db.QueryRow(
		ctx,
		"SELECT COUNT(*) FROM rentals WHERE user_id = $1 AND status = $2",
		userID,
		model.StatusPending,
	).Scan(&pendingCount)
	if err != nil {
		return 0, fmt.Errorf("menghitung pengajuan pending: %w", err)
	}
	return pendingCount, nil
}

func (r *rentalPostgresRepository) Create(ctx context.Context, rental *model.Rental) error {
	query := `
		INSERT INTO rentals (user_id, room_id, start_date, duration_months, status)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, created_at
	`
	err := r.db.QueryRow(
		ctx,
		query,
		rental.UserID,
		rental.RoomID,
		rental.StartDate,
		rental.DurationMonths,
		rental.Status,
	).Scan(&rental.ID, &rental.CreatedAt)
	if err != nil {
		if isUniqueConstraint(err, "idx_rentals_pending_user_room") {
			return ErrDuplicatePendingRental
		}
		return fmt.Errorf("menyimpan sewa: %w", err)
	}
	return nil
}

func (r *rentalPostgresRepository) CreateLog(ctx context.Context, logEntry *model.RentalStatusLog) error {
	err := r.db.QueryRow(
		ctx,
		`INSERT INTO rental_status_logs (rental_id, actor_id, from_status, to_status, note)
		 VALUES ($1, $2, $3, $4, $5)
		 RETURNING id, created_at`,
		logEntry.RentalID,
		logEntry.ActorID,
		logEntry.FromStatus,
		logEntry.ToStatus,
		logEntry.Note,
	).Scan(&logEntry.ID, &logEntry.CreatedAt)
	if err != nil {
		return fmt.Errorf("menyimpan log sewa: %w", err)
	}
	return nil
}

func (r *rentalPostgresRepository) FindByID(ctx context.Context, id uint) (*model.Rental, error) {
	query := rentalJoinSelect + " WHERE r.id = $1"
	rental, err := scanRentalWithJoin(r.db.QueryRow(ctx, query, id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRentalNotFound
		}
		return nil, fmt.Errorf("mengambil sewa: %w", err)
	}
	return rental, nil
}

// FindByIDForUpdate mengunci baris pengajuan sewa hingga transaction berakhir
// agar aksi Approve, Reject, dan Cancel yang datang bersamaan tidak saling balapan.
func (r *rentalPostgresRepository) FindByIDForUpdate(ctx context.Context, id uint) (*model.Rental, error) {
	var rental model.Rental
	err := r.db.QueryRow(
		ctx,
		`SELECT id, user_id, room_id, start_date, duration_months, status, created_at
		 FROM rentals
		 WHERE id = $1
		 FOR UPDATE`,
		id,
	).Scan(
		&rental.ID,
		&rental.UserID,
		&rental.RoomID,
		&rental.StartDate,
		&rental.DurationMonths,
		&rental.Status,
		&rental.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRentalNotFound
		}
		return nil, fmt.Errorf("mengunci data sewa: %w", err)
	}
	return &rental, nil
}

func (r *rentalPostgresRepository) FindAll(ctx context.Context) ([]model.Rental, error) {
	query := rentalJoinSelect + " ORDER BY r.id DESC"
	return r.collectRentals(r.db.Query(ctx, query))
}

func (r *rentalPostgresRepository) FindByUserID(ctx context.Context, userID uint) ([]model.Rental, error) {
	query := rentalJoinSelect + " WHERE r.user_id = $1 ORDER BY r.id DESC"
	return r.collectRentals(r.db.Query(ctx, query, userID))
}

func (r *rentalPostgresRepository) FindLogsByRentalID(ctx context.Context, rentalID uint) ([]model.RentalStatusLog, error) {
	query := `
		SELECT l.id, l.rental_id, l.actor_id, l.from_status, l.to_status, COALESCE(l.note, ''), l.created_at,
		       COALESCE(u.id, 0), COALESCE(u.name, ''), COALESCE(u.email, ''), COALESCE(u.phone, ''), COALESCE(u.role, '')
		FROM rental_status_logs l
		LEFT JOIN users u ON u.id = l.actor_id
		WHERE l.rental_id = $1
		ORDER BY l.id ASC
	`
	rows, err := r.db.Query(ctx, query, rentalID)
	if err != nil {
		return nil, fmt.Errorf("mengambil log sewa: %w", err)
	}
	defer rows.Close()

	logs := []model.RentalStatusLog{}
	for rows.Next() {
		var l model.RentalStatusLog
		var u model.User
		err := rows.Scan(
			&l.ID,
			&l.RentalID,
			&l.ActorID,
			&l.FromStatus,
			&l.ToStatus,
			&l.Note,
			&l.CreatedAt,
			&u.ID,
			&u.Name,
			&u.Email,
			&u.Phone,
			&u.Role,
		)
		if err != nil {
			return nil, fmt.Errorf("membaca row log sewa: %w", err)
		}
		if u.ID != 0 {
			l.Actor = u
		}
		logs = append(logs, l)
	}
	return logs, rows.Err()
}

func (r *rentalPostgresRepository) ExistsApprovedByRoom(ctx context.Context, roomID uint) (bool, error) {
	var exists bool
	query := "SELECT EXISTS(SELECT 1 FROM rentals WHERE room_id = $1 AND status = $2)"
	err := r.db.QueryRow(ctx, query, roomID, model.StatusApproved).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("memeriksa sewa disetujui: %w", err)
	}
	return exists, nil
}

func (r *rentalPostgresRepository) ExistsPendingByUserAndRoom(ctx context.Context, userID, roomID uint) (bool, error) {
	var exists bool
	query := "SELECT EXISTS(SELECT 1 FROM rentals WHERE user_id = $1 AND room_id = $2 AND status = $3)"
	err := r.db.QueryRow(ctx, query, userID, roomID, model.StatusPending).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("memeriksa sewa pending: %w", err)
	}
	return exists, nil
}

// TransitionStatus mengubah status sewa secara atomik hanya jika status saat ini cocok.
func (r *rentalPostgresRepository) TransitionStatus(ctx context.Context, id uint, fromStatus, toStatus string) error {
	tag, err := r.db.Exec(
		ctx,
		"UPDATE rentals SET status = $1 WHERE id = $2 AND status = $3",
		toStatus,
		id,
		fromStatus,
	)
	if err != nil {
		if isUniqueConstraint(err, "idx_rentals_approved_room") {
			return ErrApprovedRentalExists
		}
		return fmt.Errorf("memperbarui status sewa: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return ErrRentalNoLongerPending
	}
	return nil
}
