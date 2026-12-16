package service

import (
	"errors"
	"time"

	"kosku-api/app/model"
	"kosku-api/app/repository"
	"kosku-api/helper"

	"github.com/gofiber/fiber/v2"
)

type RentalService interface {
	Apply(c *fiber.Ctx) error
	GetAll(c *fiber.Ctx) error
	GetLogs(c *fiber.Ctx) error
	Approve(c *fiber.Ctx) error
	Reject(c *fiber.Ctx) error
	Cancel(c *fiber.Ctx) error
}

type rentalService struct {
	rentalRepo repository.RentalRepository
	roomRepo   repository.RoomRepository
	userRepo   repository.UserRepository
	tx         *repository.TxManager
}

func NewRentalService(
	rentalRepo repository.RentalRepository,
	roomRepo repository.RoomRepository,
	userRepo repository.UserRepository,
	tx *repository.TxManager,
) RentalService {
	return &rentalService{
		rentalRepo: rentalRepo,
		roomRepo:   roomRepo,
		userRepo:   userRepo,
		tx:         tx,
	}
}

func getUserID(c *fiber.Ctx) uint {
	if user, ok := helper.CurrentUser(c); ok {
		return user.UserID
	}
	val := c.Locals("user_id")
	switch v := val.(type) {
	case uint:
		return v
	case float64:
		return uint(v)
	case int:
		return uint(v)
	}
	return 0
}

func getRole(c *fiber.Ctx) string {
	if user, ok := helper.CurrentUser(c); ok {
		return user.Role
	}
	val := c.Locals("role")
	if s, ok := val.(string); ok {
		return s
	}
	return ""
}

// Apply godoc
// @Summary      Mengajukan penyewaan kamar
// @Description  Membuat pengajuan sewa kamar baru. Hanya pengguna dengan role penghuni yang dapat mengajukan sewa.
// @Tags         Rentals
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        request body model.RentalRequest true "Data pengajuan sewa"
// @Success      201 {object} helper.WebResponse{data=model.RentalResponse} "Pengajuan sewa berhasil dibuat"
// @Failure      400 {object} helper.WebResponse "Data pengajuan tidak valid"
// @Failure      401 {object} helper.WebResponse "Pengguna tidak terautentikasi"
// @Failure      403 {object} helper.WebResponse "Hanya penghuni yang dapat mengajukan sewa"
// @Failure      404 {object} helper.WebResponse "Kamar tidak ditemukan"
// @Failure      409 {object} helper.WebResponse "Kamar tidak tersedia atau batas pengajuan tercapai"
// @Failure      500 {object} helper.WebResponse "Kesalahan server"
// @Router       /rentals [post]
func (s *rentalService) Apply(c *fiber.Ctx) error {
	ctx, cancel := helper.ReqCtx(c)
	defer cancel()

	role := getRole(c)
	if role != model.RolePenghuni {
		return helper.Forbidden("Hanya penghuni yang dapat mengajukan sewa")
	}

	userID := getUserID(c)
	if userID == 0 {
		return helper.Unauthorized("Pengguna tidak terautentikasi")
	}

	var req model.RentalRequest
	if err := c.BodyParser(&req); err != nil {
		return helper.BadRequest("Format request tidak valid")
	}

	if req.RoomID == 0 {
		return helper.BadRequest("ID kamar wajib diisi")
	}
	if req.DurationMonths < 1 {
		return helper.BadRequest("Durasi sewa minimal 1 bulan")
	}
	if req.DurationMonths > model.MaxRentalDurationMonths {
		return helper.BadRequest("Durasi sewa maksimal 12 bulan")
	}

	location, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return helper.Internal(err)
	}
	startDate, err := time.ParseInLocation("2006-01-02", req.StartDate, location)
	if err != nil {
		return helper.BadRequest("Format tanggal mulai harus YYYY-MM-DD")
	}

	now := time.Now().In(location)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, location)
	if startDate.Before(today) {
		return helper.BadRequest("Tanggal mulai sewa tidak boleh di masa lalu")
	}
	if startDate.After(today.AddDate(1, 0, 0)) {
		return helper.BadRequest("Tanggal mulai sewa maksimal 12 bulan dari hari ini")
	}

	rental := model.Rental{
		UserID:         userID,
		RoomID:         req.RoomID,
		StartDate:      startDate,
		DurationMonths: req.DurationMonths,
		Status:         model.StatusPending,
	}

	err = s.tx.WithTx(ctx, func(tx repository.DBTX) error {
		txUser := s.userRepo.WithTx(tx)
		txRoom := s.roomRepo.WithTx(tx)
		txRental := s.rentalRepo.WithTx(tx)

		// 1. Kunci baris penghuni agar request serentak dari user yang sama antre
		// saat memeriksa batas maksimal pengajuan pending.
		if err := txUser.LockByID(ctx, userID); err != nil {
			return err
		}

		// 2. Periksa batas maksimal 3 pengajuan pending.
		pendingCount, err := txRental.CountPendingByUser(ctx, userID)
		if err != nil {
			return err
		}
		if pendingCount >= model.MaxPendingRentalsPerUser {
			return repository.ErrPendingRentalLimit
		}

		// 3. Kunci baris kamar dan pastikan masih available.
		room, err := txRoom.LockByID(ctx, req.RoomID)
		if err != nil {
			return err
		}
		if room.Status != model.RoomAvailable {
			return repository.ErrRoomUnavailable
		}

		// 4. Simpan pengajuan dan log status di dalam transaction yang sama.
		if err := txRental.Create(ctx, &rental); err != nil {
			return err
		}

		return txRental.CreateLog(ctx, &model.RentalStatusLog{
			RentalID:   rental.ID,
			ActorID:    userID,
			FromStatus: "",
			ToStatus:   model.StatusPending,
			Note:       "Pengajuan sewa dibuat",
		})
	})
	if err != nil {
		return translateRentalError(err)
	}

	resp := model.RentalResponse{
		ID:             rental.ID,
		UserID:         rental.UserID,
		RoomID:         rental.RoomID,
		StartDate:      rental.StartDate.Format("2006-01-02"),
		DurationMonths: rental.DurationMonths,
		Status:         rental.Status,
		CreatedAt:      rental.CreatedAt,
	}

	return helper.Success(c, fiber.StatusCreated, "Pengajuan sewa berhasil dibuat", resp)
}

// GetAll godoc
// @Summary      Mendapatkan daftar pengajuan sewa
// @Description  Mengambil daftar pengajuan sewa. Pemilik dapat melihat seluruh pengajuan, sedangkan penghuni hanya dapat melihat pengajuan miliknya.
// @Tags         Rentals
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} helper.WebResponse{data=[]model.RentalResponse} "Data pengajuan sewa berhasil diambil"
// @Failure      401 {object} helper.WebResponse "Pengguna tidak terautentikasi"
// @Failure      403 {object} helper.WebResponse "Akses ditolak"
// @Failure      500 {object} helper.WebResponse "Kesalahan server"
// @Router       /rentals [get]
func (s *rentalService) GetAll(c *fiber.Ctx) error {
	ctx, cancel := helper.ReqCtx(c)
	defer cancel()

	role := getRole(c)
	userID := getUserID(c)

	var rentals []model.Rental
	var err error

	if role == model.RolePemilik {
		rentals, err = s.rentalRepo.FindAll(ctx)
	} else if role == model.RolePenghuni {
		rentals, err = s.rentalRepo.FindByUserID(ctx, userID)
	} else {
		return helper.Forbidden("Akses ditolak")
	}

	if err != nil {
		return helper.Internal(err)
	}

	resp := make([]model.RentalResponse, 0, len(rentals))
	for _, item := range rentals {
		rentalItem := model.RentalResponse{
			ID:             item.ID,
			UserID:         item.UserID,
			RoomID:         item.RoomID,
			StartDate:      item.StartDate.Format("2006-01-02"),
			DurationMonths: item.DurationMonths,
			Status:         item.Status,
			CreatedAt:      item.CreatedAt,
		}
		if item.User.ID != 0 {
			rentalItem.User = &model.UserResponse{
				ID:    item.User.ID,
				Name:  item.User.Name,
				Email: item.User.Email,
				Phone: item.User.Phone,
				Role:  item.User.Role,
			}
		}
		if item.Room.ID != 0 {
			roomResp := toRoomResponse(item.Room)
			rentalItem.Room = &roomResp
		}
		resp = append(resp, rentalItem)
	}

	return helper.Success(c, fiber.StatusOK, "Berhasil mengambil data sewa", resp)
}

// GetLogs godoc
// @Summary      Mendapatkan riwayat status penyewaan
// @Description  Mengambil riwayat perubahan status pengajuan sewa berdasarkan ID. Penghuni hanya dapat melihat riwayat pengajuan miliknya, sedangkan pemilik dapat melihat seluruh riwayat.
// @Tags         Rentals
// @Produce      json
// @Security     BearerAuth
// @Param        id path int true "ID pengajuan sewa"
// @Success      200 {object} helper.WebResponse{data=[]model.RentalLogResponse} "Riwayat penyewaan berhasil diambil"
// @Failure      400 {object} helper.WebResponse "ID sewa tidak valid"
// @Failure      401 {object} helper.WebResponse "Pengguna tidak terautentikasi"
// @Failure      404 {object} helper.WebResponse "Pengajuan sewa tidak ditemukan"
// @Failure      500 {object} helper.WebResponse "Kesalahan server"
// @Router       /rentals/{id}/logs [get]
func (s *rentalService) GetLogs(c *fiber.Ctx) error {
	ctx, cancel := helper.ReqCtx(c)
	defer cancel()

	id, valid := helper.ParamID(c)
	if !valid {
		return helper.BadRequest("ID sewa tidak valid")
	}

	rental, err := s.rentalRepo.FindByID(ctx, id)
	if err != nil {
		return translateRentalError(err)
	}
	userID := getUserID(c)
	if getRole(c) == model.RolePenghuni && rental.UserID != userID {
		return helper.NotFound("Pengajuan sewa tidak ditemukan")
	}

	logs, err := s.rentalRepo.FindLogsByRentalID(ctx, id)
	if err != nil {
		return helper.Internal(err)
	}
	resp := make([]model.RentalLogResponse, 0, len(logs))
	for _, entry := range logs {
		item := model.RentalLogResponse{
			ID:         entry.ID,
			RentalID:   entry.RentalID,
			ActorID:    entry.ActorID,
			FromStatus: entry.FromStatus,
			ToStatus:   entry.ToStatus,
			Note:       entry.Note,
			CreatedAt:  entry.CreatedAt,
		}
		if entry.Actor.ID != 0 {
			item.ActorName = entry.Actor.Name
		}
		resp = append(resp, item)
	}
	return helper.Success(c, fiber.StatusOK, "Berhasil mengambil log sewa", resp)
}

// Approve godoc
// @Summary      Menyetujui pengajuan sewa
// @Description  Menyetujui pengajuan sewa yang masih berstatus pending. Hanya pengguna dengan role pemilik yang dapat menyetujui pengajuan.
// @Tags         Rentals
// @Produce      json
// @Security     BearerAuth
// @Param        id path int true "ID pengajuan sewa"
// @Success      200 {object} helper.WebResponse "Pengajuan sewa berhasil disetujui"
// @Failure      400 {object} helper.WebResponse "ID sewa tidak valid"
// @Failure      401 {object} helper.WebResponse "Pengguna tidak terautentikasi"
// @Failure      403 {object} helper.WebResponse "Hanya pemilik yang dapat menyetujui pengajuan sewa"
// @Failure      404 {object} helper.WebResponse "Pengajuan sewa tidak ditemukan"
// @Failure      409 {object} helper.WebResponse "Pengajuan sewa tidak lagi berstatus pending atau kamar tidak tersedia"
// @Failure      500 {object} helper.WebResponse "Kesalahan server"
// @Router       /rentals/{id}/approve [patch]
func (s *rentalService) Approve(c *fiber.Ctx) error {
	ctx, cancel := helper.ReqCtx(c)
	defer cancel()

	if getRole(c) != model.RolePemilik {
		return helper.Forbidden("Hanya pemilik yang dapat menyetujui pengajuan sewa")
	}

	id, valid := helper.ParamID(c)
	if !valid {
		return helper.BadRequest("ID sewa tidak valid")
	}

	actorID := getUserID(c)
	err := s.tx.WithTx(ctx, func(tx repository.DBTX) error {
		txRental := s.rentalRepo.WithTx(tx)
		txRoom := s.roomRepo.WithTx(tx)

		// Kunci baris pengajuan sewa agar tidak balapan dengan Approve/Reject/Cancel lain.
		rental, err := txRental.FindByIDForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if rental.Status != model.StatusPending {
			return repository.ErrRentalNoLongerPending
		}

		// Ubah status rental dan ambil kamar secara atomik (available -> occupied).
		if err := txRental.TransitionStatus(ctx, rental.ID, model.StatusPending, model.StatusApproved); err != nil {
			return err
		}
		if _, err := txRoom.OccupyIfAvailable(ctx, rental.RoomID); err != nil {
			return err
		}

		return txRental.CreateLog(ctx, &model.RentalStatusLog{
			RentalID:   rental.ID,
			ActorID:    actorID,
			FromStatus: model.StatusPending,
			ToStatus:   model.StatusApproved,
			Note:       "Pengajuan disetujui",
		})
	})
	if err != nil {
		return translateRentalError(err)
	}

	return helper.Success(c, fiber.StatusOK, "Pengajuan sewa berhasil disetujui", nil)
}

// Reject godoc
// @Summary      Menolak pengajuan sewa
// @Description  Menolak pengajuan sewa yang masih berstatus pending. Hanya pengguna dengan role pemilik yang dapat menolak pengajuan.
// @Tags         Rentals
// @Produce      json
// @Security     BearerAuth
// @Param        id path int true "ID pengajuan sewa"
// @Success      200 {object} helper.WebResponse "Pengajuan sewa berhasil ditolak"
// @Failure      400 {object} helper.WebResponse "ID sewa tidak valid"
// @Failure      401 {object} helper.WebResponse "Pengguna tidak terautentikasi"
// @Failure      403 {object} helper.WebResponse "Hanya pemilik yang dapat menolak pengajuan sewa"
// @Failure      404 {object} helper.WebResponse "Pengajuan sewa tidak ditemukan"
// @Failure      409 {object} helper.WebResponse "Pengajuan sewa tidak lagi berstatus pending"
// @Failure      500 {object} helper.WebResponse "Kesalahan server"
// @Router       /rentals/{id}/reject [patch]
func (s *rentalService) Reject(c *fiber.Ctx) error {
	ctx, cancel := helper.ReqCtx(c)
	defer cancel()

	if getRole(c) != model.RolePemilik {
		return helper.Forbidden("Hanya pemilik yang dapat menolak pengajuan sewa")
	}

	id, valid := helper.ParamID(c)
	if !valid {
		return helper.BadRequest("ID sewa tidak valid")
	}

	actorID := getUserID(c)
	err := s.tx.WithTx(ctx, func(tx repository.DBTX) error {
		txRental := s.rentalRepo.WithTx(tx)

		rental, err := txRental.FindByIDForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if rental.Status != model.StatusPending {
			return repository.ErrRentalNoLongerPending
		}

		if err := txRental.TransitionStatus(ctx, rental.ID, model.StatusPending, model.StatusRejected); err != nil {
			return err
		}

		return txRental.CreateLog(ctx, &model.RentalStatusLog{
			RentalID:   rental.ID,
			ActorID:    actorID,
			FromStatus: model.StatusPending,
			ToStatus:   model.StatusRejected,
			Note:       "Pengajuan ditolak",
		})
	})
	if err != nil {
		return translateRentalError(err)
	}

	return helper.Success(c, fiber.StatusOK, "Pengajuan sewa berhasil ditolak", nil)
}

// Cancel godoc
// @Summary      Membatalkan pengajuan sewa
// @Description  Membatalkan pengajuan sewa yang masih berstatus pending. Hanya penghuni pemilik pengajuan yang dapat melakukan pembatalan.
// @Tags         Rentals
// @Produce      json
// @Security     BearerAuth
// @Param        id path int true "ID pengajuan sewa"
// @Success      200 {object} helper.WebResponse "Sewa berhasil dibatalkan"
// @Failure      400 {object} helper.WebResponse "ID sewa tidak valid"
// @Failure      401 {object} helper.WebResponse "Pengguna tidak terautentikasi"
// @Failure      403 {object} helper.WebResponse "Hanya penghuni yang dapat membatalkan sewa"
// @Failure      404 {object} helper.WebResponse "Pengajuan sewa tidak ditemukan"
// @Failure      409 {object} helper.WebResponse "Pengajuan sewa tidak dapat dibatalkan karena statusnya bukan pending"
// @Failure      500 {object} helper.WebResponse "Kesalahan server"
// @Router       /rentals/{id}/cancel [patch]
func (s *rentalService) Cancel(c *fiber.Ctx) error {
	ctx, cancel := helper.ReqCtx(c)
	defer cancel()

	if getRole(c) != model.RolePenghuni {
		return helper.Forbidden("Hanya penghuni yang dapat membatalkan sewa")
	}

	id, valid := helper.ParamID(c)
	if !valid {
		return helper.BadRequest("ID sewa tidak valid")
	}

	userID := getUserID(c)
	err := s.tx.WithTx(ctx, func(tx repository.DBTX) error {
		txRental := s.rentalRepo.WithTx(tx)

		rental, err := txRental.FindByIDForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if rental.UserID != userID {
			return repository.ErrRentalNotFound
		}
		if rental.Status != model.StatusPending {
			return repository.ErrRentalNotCancellable
		}

		if err := txRental.TransitionStatus(ctx, rental.ID, model.StatusPending, model.StatusCancelled); err != nil {
			return err
		}

		return txRental.CreateLog(ctx, &model.RentalStatusLog{
			RentalID:   rental.ID,
			ActorID:    userID,
			FromStatus: model.StatusPending,
			ToStatus:   model.StatusCancelled,
			Note:       "Sewa dibatalkan oleh penghuni",
		})
	})
	if err != nil {
		return translateRentalError(err)
	}

	return helper.Success(c, fiber.StatusOK, "Sewa berhasil dibatalkan", nil)
}

func translateRentalError(err error) error {
	switch {
	case errors.Is(err, repository.ErrUserNotFound):
		return helper.Unauthorized("Pengguna tidak ditemukan")
	case errors.Is(err, repository.ErrRoomNotFound):
		return helper.NotFound("Kamar tidak ditemukan")
	case errors.Is(err, repository.ErrRentalNotFound):
		return helper.NotFound("Pengajuan sewa tidak ditemukan")
	case errors.Is(err, repository.ErrRoomUnavailable):
		return helper.NewError(fiber.StatusConflict, "ROOM_UNAVAILABLE", "Kamar tidak tersedia untuk disewa")
	case errors.Is(err, repository.ErrDuplicatePendingRental):
		return helper.NewError(fiber.StatusConflict, "DUPLICATE_PENDING_RENTAL", "Anda sudah memiliki pengajuan sewa yang berstatus pending untuk kamar ini")
	case errors.Is(err, repository.ErrPendingRentalLimit):
		return helper.NewError(fiber.StatusConflict, "PENDING_RENTAL_LIMIT", "Batas maksimal 3 pengajuan sewa pending telah tercapai")
	case errors.Is(err, repository.ErrApprovedRentalExists):
		return helper.NewError(fiber.StatusConflict, "APPROVED_RENTAL_EXISTS", "Kamar sudah memiliki sewa yang disetujui")
	case errors.Is(err, repository.ErrRentalNoLongerPending):
		return helper.NewError(fiber.StatusConflict, "RENTAL_NOT_PENDING", "Pengajuan sewa sudah tidak berstatus pending")
	case errors.Is(err, repository.ErrRentalNotCancellable):
		return helper.NewError(fiber.StatusConflict, "RENTAL_NOT_CANCELLABLE", "Pengajuan sewa hanya dapat dibatalkan saat masih pending")
	default:
		return helper.Internal(err)
	}
}
