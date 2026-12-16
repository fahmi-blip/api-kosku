package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"sync"
	"time"

	"kosku-api/app/model"
	"kosku-api/config"
	"kosku-api/database"
	"kosku-api/helper"

	"github.com/jackc/pgx/v5/pgxpool"
)

type apiResp struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

func main() {
	config.LoadEnv()

	defaultBase := "http://localhost:" + config.GetEnv("APP_PORT", "8080")
	baseURL := flag.String("base", defaultBase, "Base URL server KosKu API")
	mode := flag.String("mode", "all", "Mode uji beban: crowd, limit, race, version, atau all")
	flag.Parse()

	jwtSecret := config.GetEnv("JWT_SECRET", "")
	if len(jwtSecret) < 32 {
		fmt.Fprintln(os.Stderr, "JWT_SECRET tidak valid")
		os.Exit(1)
	}

	ctx := context.Background()
	pool, err := database.NewPool(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Gagal terhubung ke database: %v\n", err)
		os.Exit(1)
	}
	defer pool.Close()

	jwtMgr := helper.NewJWTManager(
		jwtSecret,
		config.GetEnv("JWT_ISSUER", "kosku-api"),
		time.Duration(config.GetEnvInt("JWT_ACCESS_TTL_MINUTES", 15))*time.Minute,
	)
	client := &http.Client{Timeout: 10 * time.Second}

	if err := checkHealth(client, *baseURL); err != nil {
		fmt.Fprintf(os.Stderr, "Server tidak merespons di %s: %v\n", *baseURL, err)
		os.Exit(1)
	}

	owner, err := findOrCreateUser(ctx, pool, "lt_pemilik@kosku.test", "Loadtest Pemilik", model.RolePemilik)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Gagal menyiapkan akun pemilik uji: %v\n", err)
		os.Exit(1)
	}
	ownerToken, err := jwtMgr.GenerateAccess(owner)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Gagal membuat token pemilik: %v\n", err)
		os.Exit(1)
	}

	defer cleanupLoadtestData(ctx, pool)
	cleanupLoadtestData(ctx, pool)

	allOK := true
	switch *mode {
	case "crowd":
		allOK = runCrowd(ctx, pool, client, jwtMgr, *baseURL, ownerToken, 10)
	case "limit":
		allOK = runLimit(ctx, pool, client, jwtMgr, *baseURL, 10)
	case "race":
		allOK = runRace(ctx, pool, client, jwtMgr, *baseURL, ownerToken, 10)
	case "version":
		allOK = runVersion(ctx, pool, client, *baseURL, ownerToken, 15)
	case "all":
		if !runCrowd(ctx, pool, client, jwtMgr, *baseURL, ownerToken, 5) {
			allOK = false
		}
		cleanupLoadtestData(ctx, pool)
		if !runLimit(ctx, pool, client, jwtMgr, *baseURL, 10) {
			allOK = false
		}
		cleanupLoadtestData(ctx, pool)
		if !runRace(ctx, pool, client, jwtMgr, *baseURL, ownerToken, 5) {
			allOK = false
		}
		cleanupLoadtestData(ctx, pool)
		if !runVersion(ctx, pool, client, *baseURL, ownerToken, 15) {
			allOK = false
		}
	default:
		fmt.Fprintf(os.Stderr, "Mode tidak dikenal: %s\n", *mode)
		os.Exit(1)
	}

	idleInTx, err := countIdleInTransaction(ctx, pool)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Gagal memeriksa pg_stat_activity: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("\nKoneksi 'idle in transaction' tersisa: %d\n", idleInTx)
	if idleInTx != 0 {
		allOK = false
	}

	if !allOK {
		os.Exit(1)
	}
}

// fire menjalankan n pekerjaan secara serentak menggunakan gerbang channel start.
func fire(n int, job func(i int) string) map[string]int {
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan string, n)

	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int, out chan<- string) {
			defer wg.Done()
			<-start
			out <- job(idx)
		}(i, results)
	}

	close(start)
	wg.Wait()
	close(results)

	tally := map[string]int{}
	for r := range results {
		tally[r]++
	}
	return tally
}

func runCrowd(ctx context.Context, pool *pgxpool.Pool, client *http.Client, jwtMgr *helper.JWTManager, baseURL, ownerToken string, applicants int) bool {
	fmt.Printf("\n=== [UJI CROWD] %d pengajuan ke 1 kamar di-Approve serentak ===\n", applicants)

	roomID, err := insertTestRoom(ctx, pool, "LT-CROWD-01", "Kamar Uji Crowd", model.RoomAvailable)
	if err != nil {
		fmt.Printf("GAGAL setup room: %v\n", err)
		return false
	}

	rentalIDs := make([]uint, 0, applicants)
	for i := 0; i < applicants; i++ {
		email := fmt.Sprintf("lt_crowd_%02d@kosku.test", i+1)
		u, err := findOrCreateUser(ctx, pool, email, fmt.Sprintf("Penghuni Crowd %02d", i+1), model.RolePenghuni)
		if err != nil {
			fmt.Printf("GAGAL setup user %d: %v\n", i, err)
			return false
		}
		rid, err := insertPendingRental(ctx, pool, u.ID, roomID)
		if err != nil {
			fmt.Printf("GAGAL setup rental %d: %v\n", i, err)
			return false
		}
		rentalIDs = append(rentalIDs, rid)
	}

	_ = jwtMgr
	started := time.Now()
	tally := fire(applicants, func(i int) string {
		url := fmt.Sprintf("%s/api/v1/rentals/%d/approve", baseURL, rentalIDs[i])
		code, msg := doRequest(client, http.MethodPatch, url, ownerToken, nil)
		return fmt.Sprintf("%d %s", code, msg)
	})
	elapsed := time.Since(started)

	printTally(tally, elapsed)

	var approvedCount int
	var roomStatus string
	_ = pool.QueryRow(ctx, "SELECT COUNT(*) FROM rentals WHERE room_id = $1 AND status = 'approved'", roomID).Scan(&approvedCount)
	_ = pool.QueryRow(ctx, "SELECT status FROM rooms WHERE id = $1", roomID).Scan(&roomStatus)

	ok := approvedCount == 1 && roomStatus == model.RoomOccupied && countPrefix(tally, "200 ") == 1 && countPrefix(tally, "409 ") == applicants-1
	fmt.Printf("DB: approved=%d room_status=%s -> %s\n", approvedCount, roomStatus, statusLabel(ok))
	return ok
}

func runLimit(ctx context.Context, pool *pgxpool.Pool, client *http.Client, jwtMgr *helper.JWTManager, baseURL string, attempts int) bool {
	fmt.Printf("\n=== [UJI LIMIT] 1 penghuni mengirim %d POST /rentals serentak (batas 3 pending) ===\n", attempts)

	u, err := findOrCreateUser(ctx, pool, "lt_limit_01@kosku.test", "Penghuni Limit", model.RolePenghuni)
	if err != nil {
		fmt.Printf("GAGAL setup user: %v\n", err)
		return false
	}
	token, err := jwtMgr.GenerateAccess(u)
	if err != nil {
		fmt.Printf("GAGAL token: %v\n", err)
		return false
	}

	roomIDs := make([]uint, 0, attempts)
	for i := 0; i < attempts; i++ {
		rid, err := insertTestRoom(ctx, pool, fmt.Sprintf("LT-LIMIT-%02d", i+1), fmt.Sprintf("Kamar Limit %02d", i+1), model.RoomAvailable)
		if err != nil {
			fmt.Printf("GAGAL setup room %d: %v\n", i, err)
			return false
		}
		roomIDs = append(roomIDs, rid)
	}

	startDate := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	started := time.Now()
	tally := fire(attempts, func(i int) string {
		body := map[string]any{
			"room_id":         roomIDs[i],
			"start_date":      startDate,
			"duration_months": 1,
		}
		code, msg := doRequest(client, http.MethodPost, baseURL+"/api/v1/rentals/", token, body)
		return fmt.Sprintf("%d %s", code, msg)
	})
	elapsed := time.Since(started)

	printTally(tally, elapsed)

	var pendingCount int
	_ = pool.QueryRow(ctx, "SELECT COUNT(*) FROM rentals WHERE user_id = $1 AND status = 'pending'", u.ID).Scan(&pendingCount)

	ok := pendingCount == 3 && countPrefix(tally, "201 ") == 3 && countPrefix(tally, "409 ") == attempts-3
	fmt.Printf("DB: pending=%d -> %s\n", pendingCount, statusLabel(ok))
	return ok
}

func runRace(ctx context.Context, pool *pgxpool.Pool, client *http.Client, jwtMgr *helper.JWTManager, baseURL, ownerToken string, pairs int) bool {
	fmt.Printf("\n=== [UJI RACE] %d pasang Approve vs Cancel serentak ===\n", pairs)

	type pairInfo struct {
		roomID   uint
		rentalID uint
		userTok  string
	}
	items := make([]pairInfo, 0, pairs)
	for i := 0; i < pairs; i++ {
		u, err := findOrCreateUser(ctx, pool, fmt.Sprintf("lt_race_%02d@kosku.test", i+1), fmt.Sprintf("Penghuni Race %02d", i+1), model.RolePenghuni)
		if err != nil {
			fmt.Printf("GAGAL setup user: %v\n", err)
			return false
		}
		tok, err := jwtMgr.GenerateAccess(u)
		if err != nil {
			fmt.Printf("GAGAL token: %v\n", err)
			return false
		}
		roomID, err := insertTestRoom(ctx, pool, fmt.Sprintf("LT-RACE-%02d", i+1), fmt.Sprintf("Kamar Race %02d", i+1), model.RoomAvailable)
		if err != nil {
			fmt.Printf("GAGAL setup room: %v\n", err)
			return false
		}
		rentalID, err := insertPendingRental(ctx, pool, u.ID, roomID)
		if err != nil {
			fmt.Printf("GAGAL setup rental: %v\n", err)
			return false
		}
		items = append(items, pairInfo{roomID: roomID, rentalID: rentalID, userTok: tok})
	}

	started := time.Now()
	tally := fire(pairs*2, func(i int) string {
		item := items[i/2]
		if i%2 == 0 {
			url := fmt.Sprintf("%s/api/v1/rentals/%d/approve", baseURL, item.rentalID)
			code, msg := doRequest(client, http.MethodPatch, url, ownerToken, nil)
			return fmt.Sprintf("approve:%d %s", code, msg)
		}
		url := fmt.Sprintf("%s/api/v1/rentals/%d/cancel", baseURL, item.rentalID)
		code, msg := doRequest(client, http.MethodPatch, url, item.userTok, nil)
		return fmt.Sprintf("cancel:%d %s", code, msg)
	})
	elapsed := time.Since(started)

	printTally(tally, elapsed)

	consistent := true
	approvedWins, cancelledWins := 0, 0
	for _, item := range items {
		var rStatus, rmStatus string
		_ = pool.QueryRow(ctx, "SELECT status FROM rentals WHERE id = $1", item.rentalID).Scan(&rStatus)
		_ = pool.QueryRow(ctx, "SELECT status FROM rooms WHERE id = $1", item.roomID).Scan(&rmStatus)
		switch rStatus {
		case model.StatusApproved:
			approvedWins++
			if rmStatus != model.RoomOccupied {
				consistent = false
			}
		case model.StatusCancelled:
			cancelledWins++
			if rmStatus != model.RoomAvailable {
				consistent = false
			}
		default:
			consistent = false
		}
	}

	okCount := countPrefix(tally, "approve:200 ") + countPrefix(tally, "cancel:200 ")
	conflictCount := countPrefix(tally, "approve:409 ") + countPrefix(tally, "cancel:409 ")
	ok := consistent && okCount == pairs && conflictCount == pairs
	fmt.Printf("DB: approved=%d cancelled=%d ok=%d conflict=%d -> %s\n", approvedWins, cancelledWins, okCount, conflictCount, statusLabel(ok))
	return ok
}

func runVersion(ctx context.Context, pool *pgxpool.Pool, client *http.Client, baseURL, ownerToken string, writers int) bool {
	fmt.Printf("\n=== [UJI VERSION] %d update kamar serentak dengan version=1 (optimistic locking) ===\n", writers)

	roomID, err := insertTestRoom(ctx, pool, "LT-VER-01", "Kamar Uji Version", model.RoomAvailable)
	if err != nil {
		fmt.Printf("GAGAL setup room: %v\n", err)
		return false
	}

	started := time.Now()
	tally := fire(writers, func(i int) string {
		body := map[string]any{
			"code":            "LT-VER-01",
			"name":            fmt.Sprintf("Kamar Update %02d", i+1),
			"price_per_month": 900000 + float64(i*10000),
			"facilities":      "AC, WiFi",
			"status":          model.RoomAvailable,
			"version":         1,
		}
		url := fmt.Sprintf("%s/api/v1/rooms/%d", baseURL, roomID)
		code, msg := doRequest(client, http.MethodPut, url, ownerToken, body)
		return fmt.Sprintf("%d %s", code, msg)
	})
	elapsed := time.Since(started)

	printTally(tally, elapsed)

	var version int
	_ = pool.QueryRow(ctx, "SELECT version FROM rooms WHERE id = $1", roomID).Scan(&version)

	ok := version == 2 && countPrefix(tally, "200 ") == 1 && countPrefix(tally, "409 ") == writers-1
	fmt.Printf("DB: version=%d -> %s\n", version, statusLabel(ok))
	return ok
}

func checkHealth(client *http.Client, baseURL string) error {
	resp, err := client.Get(baseURL + "/api/v1/health")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status health %d", resp.StatusCode)
	}
	return nil
}

func doRequest(client *http.Client, method, url, token string, payload any) (int, string) {
	var bodyReader io.Reader
	if payload != nil {
		b, _ := json.Marshal(payload)
		bodyReader = bytes.NewReader(b)
	}

	req, err := http.NewRequest(method, url, bodyReader)
	if err != nil {
		return 0, err.Error()
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := client.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()

	var parsed apiResp
	_ = json.NewDecoder(resp.Body).Decode(&parsed)
	return resp.StatusCode, parsed.Message
}

func findOrCreateUser(ctx context.Context, pool *pgxpool.Pool, email, name, role string) (model.User, error) {
	var u model.User
	err := pool.QueryRow(
		ctx,
		`INSERT INTO users (name, email, password_hash, phone, role)
		 VALUES ($1, $2, '!', '0800000000', $3)
		 ON CONFLICT (email) DO UPDATE SET name = EXCLUDED.name, role = EXCLUDED.role
		 RETURNING id, name, email, password_hash, COALESCE(phone, ''), role, created_at`,
		name, email, role,
	).Scan(&u.ID, &u.Name, &u.Email, &u.PasswordHash, &u.Phone, &u.Role, &u.CreatedAt)
	return u, err
}

func insertTestRoom(ctx context.Context, pool *pgxpool.Pool, code, name, status string) (uint, error) {
	var id uint
	err := pool.QueryRow(
		ctx,
		`INSERT INTO rooms (code, name, price_per_month, facilities, status, version)
		 VALUES ($1, $2, 1000000, 'Loadtest', $3, 1)
		 RETURNING id`,
		code, name, status,
	).Scan(&id)
	return id, err
}

func insertPendingRental(ctx context.Context, pool *pgxpool.Pool, userID, roomID uint) (uint, error) {
	var id uint
	err := pool.QueryRow(
		ctx,
		`INSERT INTO rentals (user_id, room_id, start_date, duration_months, status)
		 VALUES ($1, $2, CURRENT_DATE + 1, 1, 'pending')
		 RETURNING id`,
		userID, roomID,
	).Scan(&id)
	return id, err
}

func cleanupLoadtestData(ctx context.Context, pool *pgxpool.Pool) {
	_, _ = pool.Exec(ctx, `
		DELETE FROM rental_status_logs
		WHERE rental_id IN (
			SELECT r.id FROM rentals r
			JOIN rooms rm ON rm.id = r.room_id
			WHERE rm.code LIKE 'LT-%'
		)
		OR actor_id IN (SELECT id FROM users WHERE email LIKE 'lt\_%@kosku.test' ESCAPE '\')
	`)
	_, _ = pool.Exec(ctx, `
		DELETE FROM rentals
		WHERE room_id IN (SELECT id FROM rooms WHERE code LIKE 'LT-%')
		   OR user_id IN (SELECT id FROM users WHERE email LIKE 'lt\_%@kosku.test' ESCAPE '\')
	`)
	_, _ = pool.Exec(ctx, `DELETE FROM rooms WHERE code LIKE 'LT-%'`)
	_, _ = pool.Exec(ctx, `DELETE FROM refresh_tokens WHERE user_id IN (SELECT id FROM users WHERE email LIKE 'lt\_%@kosku.test' ESCAPE '\')`)
	_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email LIKE 'lt\_%@kosku.test' ESCAPE '\'`)
}

func countIdleInTransaction(ctx context.Context, pool *pgxpool.Pool) (int, error) {
	var count int
	err := pool.QueryRow(
		ctx,
		`SELECT COUNT(*) FROM pg_stat_activity
		 WHERE datname = current_database() AND state = 'idle in transaction'`,
	).Scan(&count)
	return count, err
}

func printTally(tally map[string]int, elapsed time.Duration) {
	keys := make([]string, 0, len(tally))
	for k := range tally {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Printf("  %-52s %d\n", k, tally[k])
	}
	fmt.Printf("waktu total : %s\n", elapsed.Round(time.Millisecond))
}

func countPrefix(tally map[string]int, prefix string) int {
	total := 0
	for k, v := range tally {
		if len(k) >= len(prefix) && k[:len(prefix)] == prefix {
			total += v
		}
	}
	return total
}

func statusLabel(ok bool) string {
	if ok {
		return "KONSISTEN"
	}
	return "GAGAL"
}
