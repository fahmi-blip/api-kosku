package service

import (
	"context"
	"errors"
	"net/mail"
	"strings"
	"time"

	"kosku-api/app/model"
	"kosku-api/app/repository"
	"kosku-api/helper"

	"github.com/gofiber/fiber/v2"
)

type AuthService interface {
	Register(c *fiber.Ctx) error
	Login(c *fiber.Ctx) error
	Refresh(c *fiber.Ctx) error
	Logout(c *fiber.Ctx) error
	Me(c *fiber.Ctx) error
}

type authService struct {
	userRepo   repository.UserRepository
	tokenRepo  repository.TokenRepository
	tx         *repository.TxManager
	jwtManager *helper.JWTManager
	refreshTTL time.Duration
}

func NewAuthService(
	userRepo repository.UserRepository,
	tokenRepo repository.TokenRepository,
	tx *repository.TxManager,
	jwtManager *helper.JWTManager,
	refreshTTL time.Duration,
) AuthService {
	return &authService{
		userRepo:   userRepo,
		tokenRepo:  tokenRepo,
		tx:         tx,
		jwtManager: jwtManager,
		refreshTTL: refreshTTL,
	}
}

// Register godoc
// @Summary      Registrasi pengguna baru
// @Description  Mendaftarkan pengguna baru sebagai penghuni KosKu.
// @Tags         Authentication
// @Accept       json
// @Produce      json
// @Param        request body model.RegisterRequest true "Data registrasi pengguna"
// @Success      201 {object} helper.WebResponse{data=model.UserResponse} "Registrasi berhasil"
// @Failure      400 {object} helper.WebResponse "Format request atau data tidak valid"
// @Failure      409 {object} helper.WebResponse "Email sudah terdaftar"
// @Failure      500 {object} helper.WebResponse "Kesalahan server"
// @Router       /auth/register [post]
func (s *authService) Register(c *fiber.Ctx) error {
	ctx, cancel := helper.ReqCtx(c)
	defer cancel()

	var req model.RegisterRequest
	if err := c.BodyParser(&req); err != nil {
		return helper.Error(c, fiber.StatusBadRequest, "Format request tidak valid")
	}

	req.Name = strings.TrimSpace(req.Name)
	req.Email = strings.TrimSpace(strings.ToLower(req.Email))
	req.Phone = strings.TrimSpace(req.Phone)

	if req.Name == "" {
		return helper.Error(c, fiber.StatusBadRequest, "Nama wajib diisi")
	}

	if _, err := mail.ParseAddress(req.Email); err != nil {
		return helper.Error(c, fiber.StatusBadRequest, "Format email tidak valid")
	}

	if len(req.Password) < 8 {
		return helper.Error(c, fiber.StatusBadRequest, "Password minimal 8 karakter")
	}

	existingUser, _ := s.userRepo.FindByEmail(ctx, req.Email)
	if existingUser != nil {
		helper.VerifyDummyPassword(req.Password)
		return helper.Error(c, fiber.StatusConflict, "Email sudah terdaftar")
	}

	hash, err := helper.HashPassword(req.Password)
	if err != nil {
		return helper.Internal(err)
	}

	user := model.User{
		Name:         req.Name,
		Email:        req.Email,
		PasswordHash: hash,
		Phone:        req.Phone,
		Role:         model.RolePenghuni,
	}

	if err := s.userRepo.Create(ctx, &user); err != nil {
		return helper.Internal(err)
	}

	resp := model.UserResponse{
		ID:    user.ID,
		Name:  user.Name,
		Email: user.Email,
		Phone: user.Phone,
		Role:  user.Role,
	}

	return helper.Success(c, fiber.StatusCreated, "Registrasi berhasil", resp)
}

// Login godoc
// @Summary      Login pengguna
// @Description  Melakukan autentikasi dan menghasilkan access token serta refresh token.
// @Tags         Authentication
// @Accept       json
// @Produce      json
// @Param        request body model.LoginRequest true "Email dan password pengguna"
// @Success      200 {object} helper.WebResponse{data=model.AuthResponse} "Login berhasil"
// @Failure      400 {object} helper.WebResponse "Format request tidak valid atau data kosong"
// @Failure      401 {object} helper.WebResponse "Email atau password salah"
// @Failure      500 {object} helper.WebResponse "Kesalahan server"
// @Router       /auth/login [post]
func (s *authService) Login(c *fiber.Ctx) error {
	ctx, cancel := helper.ReqCtx(c)
	defer cancel()

	var req model.LoginRequest
	if err := c.BodyParser(&req); err != nil {
		return helper.Error(c, fiber.StatusBadRequest, "Format request tidak valid")
	}

	req.Email = strings.TrimSpace(strings.ToLower(req.Email))
	if req.Email == "" || req.Password == "" {
		return helper.Error(c, fiber.StatusBadRequest, "Email dan password wajib diisi")
	}

	user, err := s.userRepo.FindByEmail(ctx, req.Email)
	if err != nil || user == nil {
		helper.VerifyDummyPassword(req.Password)
		return helper.Error(c, fiber.StatusUnauthorized, "Email atau password salah")
	}

	if !helper.CheckPassword(req.Password, user.PasswordHash) {
		return helper.Error(c, fiber.StatusUnauthorized, "Email atau password salah")
	}

	pair, err := s.issueTokenPair(ctx, user)
	if err != nil {
		return helper.Internal(err)
	}

	resp := model.AuthResponse{
		Token: *pair,
		User: model.UserResponse{
			ID:    user.ID,
			Name:  user.Name,
			Email: user.Email,
			Phone: user.Phone,
			Role:  user.Role,
		},
	}

	return helper.Success(c, fiber.StatusOK, "Login berhasil", resp)
}

// Refresh godoc
// @Summary      Memperbarui access token
// @Description  Menggunakan refresh token untuk mendapatkan pasangan access token dan refresh token baru.
// @Tags         Authentication
// @Accept       json
// @Produce      json
// @Param        request body model.RefreshRequest true "Refresh token"
// @Success      200 {object} helper.WebResponse{data=model.TokenPair} "Token berhasil diperbarui"
// @Failure      400 {object} helper.WebResponse "Refresh token wajib diisi"
// @Failure      401 {object} helper.WebResponse "Refresh token tidak valid atau kedaluwarsa"
// @Failure      500 {object} helper.WebResponse "Kesalahan server"
// @Router       /auth/refresh [post]
func (s *authService) Refresh(c *fiber.Ctx) error {
	ctx, cancel := helper.ReqCtx(c)
	defer cancel()

	var req model.RefreshRequest
	if err := c.BodyParser(&req); err != nil || strings.TrimSpace(req.RefreshToken) == "" {
		return helper.Error(c, fiber.StatusBadRequest, "refresh_token wajib diisi")
	}

	hash := helper.SHA256Hex(strings.TrimSpace(req.RefreshToken))

	pre, err := s.tokenRepo.FindByHash(ctx, hash)
	if err != nil {
		return helper.Internal(err)
	}
	if pre == nil {
		return helper.Error(c, fiber.StatusUnauthorized, "Refresh token tidak valid")
	}

	var pair *model.TokenPair
	var reusedUserID uint

	err = s.tx.WithTx(ctx, func(tx repository.DBTX) error {
		txUsers := s.userRepo.WithTx(tx)
		txTokens := s.tokenRepo.WithTx(tx)

		if err := txUsers.LockByID(ctx, pre.UserID); err != nil {
			return err
		}

		stored, err := txTokens.FindByHashForUpdate(ctx, hash)
		if err != nil {
			return err
		}
		if stored == nil {
			return repository.ErrRefreshTokenNotFound
		}

		if stored.RevokedAt != nil {
			reusedUserID = stored.UserID
			return repository.ErrRefreshTokenReused
		}

		if !stored.ExpiresAt.After(time.Now()) {
			return repository.ErrRefreshTokenExpired
		}

		user, err := txUsers.FindByID(ctx, stored.UserID)
		if err != nil {
			return err
		}
		if user == nil {
			return repository.ErrUserNotFound
		}

		revoked, err := txTokens.RevokeByID(ctx, stored.ID)
		if err != nil {
			return err
		}
		if !revoked {
			reusedUserID = stored.UserID
			return repository.ErrRefreshTokenReused
		}

		nextPair, replacement, err := s.buildTokenPair(user)
		if err != nil {
			return err
		}
		if err := txTokens.Create(ctx, replacement); err != nil {
			return err
		}

		pair = nextPair
		return nil
	})
	if err != nil {
		if errors.Is(err, repository.ErrRefreshTokenReused) && reusedUserID != 0 {
			if revokeErr := s.tokenRepo.RevokeAllByUser(ctx, reusedUserID); revokeErr != nil {
				return helper.Internal(revokeErr)
			}
		}
		switch {
		case errors.Is(err, repository.ErrRefreshTokenReused),
			errors.Is(err, repository.ErrRefreshTokenExpired),
			errors.Is(err, repository.ErrRefreshTokenNotFound):
			return helper.Error(c, fiber.StatusUnauthorized, "Refresh token tidak valid")
		case errors.Is(err, repository.ErrUserNotFound):
			return helper.Error(c, fiber.StatusUnauthorized, "Pengguna tidak ditemukan")
		default:
			return helper.Internal(err)
		}
	}

	return helper.Success(c, fiber.StatusOK, "Token berhasil diperbarui", pair)
}

// Logout godoc
// @Summary      Logout pengguna
// @Description  Mengakhiri sesi pengguna dengan mencabut seluruh refresh token yang masih aktif.
// @Tags         Authentication
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} helper.WebResponse "Logout berhasil"
// @Failure      401 {object} helper.WebResponse "Pengguna tidak terautentikasi"
// @Failure      500 {object} helper.WebResponse "Kesalahan server"
// @Router       /auth/logout [post]
func (s *authService) Logout(c *fiber.Ctx) error {
	ctx, cancel := helper.ReqCtx(c)
	defer cancel()

	authUser, ok := helper.CurrentUser(c)
	if !ok || authUser.UserID == 0 {
		return helper.Error(c, fiber.StatusUnauthorized, "Pengguna tidak terautentikasi")
	}

	if err := s.tokenRepo.RevokeAllByUser(ctx, authUser.UserID); err != nil {
		return helper.Internal(err)
	}

	return helper.Success(c, fiber.StatusOK, "Logout berhasil", nil)
}

// Me godoc
// @Summary      Mendapatkan profil pengguna
// @Description  Mengambil informasi profil pengguna yang sedang login berdasarkan access token.
// @Tags         Authentication
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} helper.WebResponse{data=model.UserResponse} "Profil pengguna berhasil diambil"
// @Failure      401 {object} helper.WebResponse "Pengguna tidak terautentikasi"
// @Failure      404 {object} helper.WebResponse "Pengguna tidak ditemukan"
// @Failure      500 {object} helper.WebResponse "Kesalahan server"
// @Router       /auth/me [get]
func (s *authService) Me(c *fiber.Ctx) error {
	ctx, cancel := helper.ReqCtx(c)
	defer cancel()

	authUser, ok := helper.CurrentUser(c)
	if !ok {
		return helper.Error(c, fiber.StatusUnauthorized, "Pengguna tidak terautentikasi")
	}

	user, err := s.userRepo.FindByID(ctx, authUser.UserID)
	if err != nil {
		return helper.Internal(err)
	}
	if user == nil {
		return helper.Error(c, fiber.StatusNotFound, "Data pengguna tidak ditemukan")
	}

	resp := model.UserResponse{
		ID:    user.ID,
		Name:  user.Name,
		Email: user.Email,
		Phone: user.Phone,
		Role:  user.Role,
	}

	return helper.Success(c, fiber.StatusOK, "Berhasil mengambil profil pengguna", resp)
}

func (s *authService) issueTokenPair(ctx context.Context, user *model.User) (*model.TokenPair, error) {
	pair, refreshToken, err := s.buildTokenPair(user)
	if err != nil {
		return nil, err
	}
	if err := s.tokenRepo.Create(ctx, refreshToken); err != nil {
		return nil, err
	}
	return pair, nil
}

func (s *authService) buildTokenPair(user *model.User) (*model.TokenPair, *model.RefreshToken, error) {
	access, err := s.jwtManager.GenerateAccess(*user)
	if err != nil {
		return nil, nil, err
	}

	raw, err := helper.RandomToken(32)
	if err != nil {
		return nil, nil, err
	}

	rt := &model.RefreshToken{
		UserID:    user.ID,
		TokenHash: helper.SHA256Hex(raw),
		ExpiresAt: time.Now().Add(s.refreshTTL),
	}
	return &model.TokenPair{
		AccessToken:  access,
		RefreshToken: raw,
		TokenType:    "Bearer",
		ExpiresIn:    int(s.jwtManager.AccessTTL().Seconds()),
	}, rt, nil
}
