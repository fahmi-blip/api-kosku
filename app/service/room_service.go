package service

import (
	"errors"

	"kosku-api/app/model"
	"kosku-api/app/repository"
	"kosku-api/helper"

	"github.com/gofiber/fiber/v2"
)

type RoomService interface {
	GetAll(c *fiber.Ctx) error
	GetAvailable(c *fiber.Ctx) error
	GetByID(c *fiber.Ctx) error
	Create(c *fiber.Ctx) error
	Update(c *fiber.Ctx) error
	Delete(c *fiber.Ctx) error
}

type roomService struct {
	roomRepo repository.RoomRepository
}

func NewRoomService(roomRepo repository.RoomRepository) RoomService {
	return &roomService{roomRepo: roomRepo}
}

func toRoomResponse(r model.Room) model.RoomResponse {
	return model.RoomResponse{
		ID:            r.ID,
		Code:          r.Code,
		Name:          r.Name,
		PricePerMonth: r.PricePerMonth,
		Facilities:    r.Facilities,
		Status:        r.Status,
		Version:       r.Version,
		CreatedAt:     r.CreatedAt,
	}
}

// GetAll godoc
// @Summary      Mendapatkan semua data kamar
// @Description  Mengambil daftar seluruh kamar yang terdaftar di KosKu.
// @Tags         Rooms
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} helper.WebResponse{data=[]model.RoomResponse} "Data kamar berhasil diambil"
// @Failure      500 {object} helper.WebResponse "Kesalahan server"
// @Router       /rooms [get]
func (s *roomService) GetAll(c *fiber.Ctx) error {
	ctx, cancel := helper.ReqCtx(c)
	defer cancel()

	rooms, err := s.roomRepo.FindAll(ctx)
	if err != nil {
		return helper.Internal(err)
	}

	resp := make([]model.RoomResponse, 0, len(rooms))
	for _, r := range rooms {
		resp = append(resp, toRoomResponse(r))
	}

	return helper.Success(c, fiber.StatusOK, "Berhasil mengambil data kamar", resp)
}

// GetByID godoc
// @Summary      Mendapatkan detail kamar
// @Description  Mengambil detail kamar berdasarkan ID kamar.
// @Tags         Rooms
// @Produce      json
// @Security     BearerAuth
// @Param        id path int true "ID kamar"
// @Success      200 {object} helper.WebResponse{data=model.RoomResponse} "Detail kamar berhasil diambil"
// @Failure      400 {object} helper.WebResponse "ID kamar tidak valid"
// @Failure      404 {object} helper.WebResponse "Kamar tidak ditemukan"
// @Failure      500 {object} helper.WebResponse "Kesalahan server"
// @Router       /rooms/{id} [get]
func (s *roomService) GetByID(c *fiber.Ctx) error {
	ctx, cancel := helper.ReqCtx(c)
	defer cancel()

	id, valid := helper.ParamID(c)
	if !valid {
		return helper.BadRequest("ID kamar tidak valid")
	}

	room, err := s.roomRepo.FindByID(ctx, id)
	if err != nil {
		return translateRoomError(err)
	}

	return helper.Success(c, fiber.StatusOK, "Berhasil mengambil detail kamar", toRoomResponse(*room))
}

// GetAvailable godoc
// @Summary      Mendapatkan daftar kamar tersedia
// @Description  Mengambil daftar kamar dengan status available yang dapat disewa.
// @Tags         Rooms
// @Produce      json
// @Success      200 {object} helper.WebResponse{data=[]model.RoomResponse} "Data kamar tersedia berhasil diambil"
// @Failure      500 {object} helper.WebResponse "Kesalahan server"
// @Router       /rooms/available [get]
func (s *roomService) GetAvailable(c *fiber.Ctx) error {
	ctx, cancel := helper.ReqCtx(c)
	defer cancel()

	rooms, err := s.roomRepo.FindAvailable(ctx)
	if err != nil {
		return helper.Internal(err)
	}

	resp := make([]model.RoomResponse, 0, len(rooms))
	for _, r := range rooms {
		resp = append(resp, toRoomResponse(r))
	}

	return helper.Success(c, fiber.StatusOK, "Berhasil mengambil data kamar tersedia", resp)
}

// Create godoc
// @Summary      Membuat data kamar baru
// @Description  Menambahkan kamar baru ke dalam sistem KosKu.
// @Tags         Rooms
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        request body model.RoomRequest true "Data kamar baru"
// @Success      201 {object} helper.WebResponse{data=model.RoomResponse} "Kamar berhasil dibuat"
// @Failure      400 {object} helper.WebResponse "Data kamar tidak valid"
// @Failure      409 {object} helper.WebResponse "Kode kamar sudah digunakan"
// @Failure      500 {object} helper.WebResponse "Kesalahan server"
// @Router       /rooms [post]
func (s *roomService) Create(c *fiber.Ctx) error {
	ctx, cancel := helper.ReqCtx(c)
	defer cancel()

	var req model.RoomRequest
	if err := c.BodyParser(&req); err != nil {
		return helper.BadRequest("Format request tidak valid")
	}

	if req.Code == "" {
		return helper.BadRequest("Kode kamar wajib diisi")
	}
	if req.Name == "" {
		return helper.BadRequest("Nama kamar wajib diisi")
	}
	if req.PricePerMonth <= 0 {
		return helper.BadRequest("Harga sewa per bulan harus lebih dari 0")
	}

	status := req.Status
	if status == "" {
		status = model.RoomAvailable
	}
	if status != model.RoomAvailable && status != model.RoomOccupied && status != model.RoomMaintenance {
		return helper.BadRequest("Status kamar tidak valid")
	}

	room := model.Room{
		Code:          req.Code,
		Name:          req.Name,
		PricePerMonth: req.PricePerMonth,
		Facilities:    req.Facilities,
		Status:        status,
	}

	if err := s.roomRepo.Create(ctx, &room); err != nil {
		return translateRoomError(err)
	}

	return helper.Success(c, fiber.StatusCreated, "Kamar berhasil dibuat", toRoomResponse(room))
}

// Update mengubah data kamar dengan optimistic locking (kolom version).
// Satu pernyataan UPDATE saja, sehingga tidak perlu WithTx.

// Update godoc
// @Summary      Memperbarui data kamar
// @Description  Mengubah informasi kamar berdasarkan ID dengan mekanisme optimistic locking menggunakan version.
// @Tags         Rooms
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        id path int true "ID kamar"
// @Param        request body model.RoomRequest true "Data kamar yang diperbarui"
// @Success      200 {object} helper.WebResponse{data=model.RoomResponse} "Kamar berhasil diperbarui"
// @Failure      400 {object} helper.WebResponse "ID atau data kamar tidak valid"
// @Failure      404 {object} helper.WebResponse "Kamar tidak ditemukan"
// @Failure      409 {object} helper.WebResponse "Kode kamar sudah digunakan atau version conflict"
// @Failure      500 {object} helper.WebResponse "Kesalahan server"
// @Router       /rooms/{id} [put]
func (s *roomService) Update(c *fiber.Ctx) error {
	ctx, cancel := helper.ReqCtx(c)
	defer cancel()

	id, valid := helper.ParamID(c)
	if !valid {
		return helper.BadRequest("ID kamar tidak valid")
	}

	var req model.RoomRequest
	if err := c.BodyParser(&req); err != nil {
		return helper.BadRequest("Format request tidak valid")
	}

	if req.Code == "" {
		return helper.BadRequest("Kode kamar tidak boleh kosong")
	}
	if req.Name == "" {
		return helper.BadRequest("Nama kamar tidak boleh kosong")
	}
	if req.PricePerMonth <= 0 {
		return helper.BadRequest("Harga sewa per bulan harus lebih dari 0")
	}
	if req.Version < 1 {
		return helper.BadRequest("Version kamar wajib diisi (minimal 1)")
	}
	if req.Status != "" && req.Status != model.RoomAvailable && req.Status != model.RoomOccupied && req.Status != model.RoomMaintenance {
		return helper.BadRequest("Status kamar tidak valid")
	}

	status := req.Status
	if status == "" {
		current, err := s.roomRepo.FindByID(ctx, id)
		if err != nil {
			return translateRoomError(err)
		}
		status = current.Status
	}

	room := model.Room{
		ID:            id,
		Code:          req.Code,
		Name:          req.Name,
		PricePerMonth: req.PricePerMonth,
		Facilities:    req.Facilities,
		Status:        status,
		Version:       req.Version,
	}

	if err := s.roomRepo.Update(ctx, &room); err != nil {
		return translateRoomError(err)
	}

	return helper.Success(c, fiber.StatusOK, "Kamar berhasil diperbarui", toRoomResponse(room))
}

// Delete godoc
// @Summary      Menghapus data kamar
// @Description  Menghapus kamar berdasarkan ID selama kamar tidak sedang ditempati dan tidak memiliki riwayat penyewaan.
// @Tags         Rooms
// @Produce      json
// @Security     BearerAuth
// @Param        id path int true "ID kamar"
// @Success      200 {object} helper.WebResponse "Kamar berhasil dihapus"
// @Failure      400 {object} helper.WebResponse "ID kamar tidak valid"
// @Failure      404 {object} helper.WebResponse "Kamar tidak ditemukan"
// @Failure      409 {object} helper.WebResponse "Kamar sedang ditempati atau memiliki riwayat sewa"
// @Failure      500 {object} helper.WebResponse "Kesalahan server"
// @Router       /rooms/{id} [delete]
func (s *roomService) Delete(c *fiber.Ctx) error {
	ctx, cancel := helper.ReqCtx(c)
	defer cancel()

	id, valid := helper.ParamID(c)
	if !valid {
		return helper.BadRequest("ID kamar tidak valid")
	}

	if err := s.roomRepo.DeleteIfNotOccupied(ctx, id); err != nil {
		return translateRoomError(err)
	}

	return helper.Success(c, fiber.StatusOK, "Kamar berhasil dihapus", nil)
}

func translateRoomError(err error) error {
	switch {
	case errors.Is(err, repository.ErrRoomNotFound):
		return helper.NotFound("Kamar tidak ditemukan")
	case errors.Is(err, repository.ErrRoomCodeExists):
		return helper.NewError(fiber.StatusConflict, "ROOM_CODE_EXISTS", "Kode kamar sudah digunakan")
	case errors.Is(err, repository.ErrRoomVersionConflict):
		return helper.NewError(fiber.StatusConflict, "VERSION_CONFLICT", "Data kamar sudah diubah pihak lain, muat ulang lalu coba lagi")
	case errors.Is(err, repository.ErrRoomOccupied):
		return helper.NewError(fiber.StatusConflict, "ROOM_OCCUPIED", "Kamar berstatus occupied tidak boleh dihapus")
	case errors.Is(err, repository.ErrRoomHasRentals):
		return helper.NewError(fiber.StatusConflict, "ROOM_HAS_RENTALS", "Kamar memiliki riwayat sewa sehingga tidak dapat dihapus")
	default:
		return helper.Internal(err)
	}
}
