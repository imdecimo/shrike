package team

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/auth"
	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/store/db"
)

const (
	// MaxImportRows caps one CSV batch by row count. Rows may reference existing
	// accounts, so this is a sheet-format limit, not a bound on request work;
	// MaxImportAccounts is the work bound.
	MaxImportRows = 500

	// MaxImportAccounts caps unique usernames per batch. Every new account costs
	// one argon2id hash (64 MiB, t=3, roughly 30–50 ms), so 200 accounts stay
	// inside the router's 30 s request deadline with margin on a slow host,
	// while batches of thousands would cancel mid-hash and roll back.
	MaxImportAccounts = 200

	maxAffiliationRunes = 128

	// importInviteCodeAttempts bounds invite-code retries inside the import
	// transaction; a 64-bit code collides only by cosmic accident.
	importInviteCodeAttempts = 3

	teamImportLockPrefix = "team-import:"
)

// ErrEventNotEditable reports that the event left draft/registration before the
// import transaction could lock it. Nothing has been written when it is
// returned; callers map it to a 409.
var ErrEventNotEditable = errors.New("event not editable")

var importHeader = []string{"team_name", "affiliation", "captain_username", "member_usernames"}

// FieldError is one row/field problem found while parsing or importing a CSV
// batch. Row is the CSV line number, so the header is line 1.
type FieldError struct {
	Row     int    `json:"row"`
	Field   string `json:"field"`
	Message string `json:"message"`
}

// ValidationError bundles every row/field problem of one batch. Callers can map
// it to a 400 response; nothing has been written when it is returned.
type ValidationError struct {
	FieldErrors []FieldError
}

func (e *ValidationError) Error() string {
	if len(e.FieldErrors) == 0 {
		return "CSV 导入校验失败"
	}
	first := e.FieldErrors[0]
	if first.Row > 0 {
		return fmt.Sprintf("第 %d 行 %s：%s", first.Row, first.Field, first.Message)
	}
	return fmt.Sprintf("%s：%s", first.Field, first.Message)
}

// TooManyAccountsError reports a batch with more unique usernames than
// MaxImportAccounts. It is detected before any password hashing or database
// write, because hashing one account per argon2id call is what makes an
// oversized batch exceed the request deadline.
type TooManyAccountsError struct {
	Accounts int
	Limit    int
}

func (e *TooManyAccountsError) Error() string {
	return fmt.Sprintf("单次最多导入 %d 个账号，本次 %d 个", e.Limit, e.Accounts)
}

// ImportRow is one parsed CSV record: a team with a captain and optional
// members. Members never include the captain.
type ImportRow struct {
	Line        int
	TeamName    string
	Affiliation string
	Captain     string
	Members     []string
}

func (r ImportRow) usernames() []string {
	out := make([]string, 0, len(r.Members)+1)
	out = append(out, r.Captain)
	return append(out, r.Members...)
}

// ParseCSV reads and validates a whole import sheet before anything touches the
// database. The header must be exactly
// team_name,affiliation,captain_username,member_usernames; member_usernames is
// semicolon-separated and may be empty. Every row problem is collected into a
// single *ValidationError so the operator can fix the sheet in one pass.
func ParseCSV(r io.Reader, maxTeamSize int) ([]ImportRow, error) {
	if r == nil {
		return nil, &ValidationError{FieldErrors: []FieldError{{Row: 1, Field: "header", Message: "缺少 CSV 内容"}}}
	}
	cr := csv.NewReader(r)
	// Column counts are checked per row below so one short row does not abort
	// the remaining rows.
	cr.FieldsPerRecord = -1

	header, err := cr.Read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, importHeaderError()
		}
		return nil, csvReadError(err)
	}
	if len(header) > 0 {
		header[0] = strings.TrimPrefix(header[0], "\ufeff")
	}
	if !validImportHeader(header) {
		return nil, importHeaderError()
	}

	var (
		rows []ImportRow
		errs []FieldError
	)
	for {
		record, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, csvReadError(err)
		}
		line, _ := cr.FieldPos(0)
		if len(rows) >= MaxImportRows {
			errs = append(errs, FieldError{
				Row: line, Field: "rows",
				Message: fmt.Sprintf("单次最多导入 %d 支队伍", MaxImportRows),
			})
			break
		}
		if len(record) != len(importHeader) {
			errs = append(errs, FieldError{
				Row: line, Field: "row",
				Message: fmt.Sprintf("每行必须为 %d 列", len(importHeader)),
			})
			continue
		}
		rows = append(rows, ImportRow{
			Line:        line,
			TeamName:    strings.TrimSpace(record[0]),
			Affiliation: strings.TrimSpace(record[1]),
			Captain:     strings.TrimSpace(record[2]),
			Members:     splitImportMembers(record[3]),
		})
	}
	if len(rows) == 0 && len(errs) == 0 {
		errs = append(errs, FieldError{Row: 1, Field: "rows", Message: "CSV 中没有可导入的队伍"})
	}
	// Account count is checked before row semantics so an oversized sheet is
	// rejected with one clear reason; it is also the check that keeps the later
	// argon2 hashing inside the request deadline.
	if len(errs) == 0 {
		if n := countImportAccounts(rows); n > MaxImportAccounts {
			return nil, &TooManyAccountsError{Accounts: n, Limit: MaxImportAccounts}
		}
	}
	errs = append(errs, validateImportRows(rows, maxTeamSize)...)
	if len(errs) > 0 {
		return nil, &ValidationError{FieldErrors: errs}
	}
	return rows, nil
}

// countImportAccounts counts unique usernames in the batch, case-insensitively
// to match CITEXT.
func countImportAccounts(rows []ImportRow) int {
	seen := make(map[string]struct{}, len(rows)*2)
	for _, row := range rows {
		for _, username := range row.usernames() {
			if username == "" {
				continue
			}
			seen[strings.ToLower(username)] = struct{}{}
		}
	}
	return len(seen)
}

func importHeaderError() error {
	return &ValidationError{FieldErrors: []FieldError{{
		Row: 1, Field: "header",
		Message: "表头必须为 " + strings.Join(importHeader, ","),
	}}}
}

func validImportHeader(header []string) bool {
	if len(header) != len(importHeader) {
		return false
	}
	for i, cell := range header {
		if strings.TrimSpace(cell) != importHeader[i] {
			return false
		}
	}
	return true
}

func splitImportMembers(raw string) []string {
	members := make([]string, 0, 4)
	for _, part := range strings.Split(raw, ";") {
		if name := strings.TrimSpace(part); name != "" {
			members = append(members, name)
		}
	}
	return members
}

// csvReadError keeps I/O failures (for example http.MaxBytesReader tripping)
// unwrappable while reporting CSV syntax errors as row problems.
func csvReadError(err error) error {
	var parseErr *csv.ParseError
	if errors.As(err, &parseErr) {
		return &ValidationError{FieldErrors: []FieldError{{
			Row: parseErr.StartLine, Field: "row", Message: "CSV 格式错误",
		}}}
	}
	return fmt.Errorf("read csv: %w", err)
}

// validateImportRows enforces every batch-level rule ParseCSV promises. Import
// calls it again so a caller that builds rows by hand cannot bypass it.
func validateImportRows(rows []ImportRow, maxTeamSize int) []FieldError {
	var errs []FieldError
	seenTeams := make(map[string]int, len(rows))
	seenUsers := make(map[string]int, len(rows)*2)

	for _, row := range rows {
		if err := ValidName(row.TeamName); err != nil {
			errs = append(errs, FieldError{Row: row.Line, Field: "team_name", Message: err.Error()})
		} else if prev, dup := seenTeams[row.TeamName]; dup {
			errs = append(errs, FieldError{
				Row: row.Line, Field: "team_name",
				Message: fmt.Sprintf("队名与第 %d 行重复", prev),
			})
		} else {
			seenTeams[row.TeamName] = row.Line
		}

		if n := utf8.RuneCountInString(row.Affiliation); n > maxAffiliationRunes {
			errs = append(errs, FieldError{
				Row: row.Line, Field: "affiliation",
				Message: fmt.Sprintf("单位名称不能超过 %d 个字符", maxAffiliationRunes),
			})
		}

		if row.Captain == "" {
			errs = append(errs, FieldError{Row: row.Line, Field: "captain_username", Message: "队长用户名不能为空"})
		} else if !ValidUsername(row.Captain) {
			errs = append(errs, FieldError{
				Row: row.Line, Field: "captain_username",
				Message: fmt.Sprintf("队长用户名 %q 不合法：需为 3–32 位字母、数字、下划线或短横线", row.Captain),
			})
		}

		unique := make(map[string]struct{}, len(row.Members)+1)
		if row.Captain != "" {
			unique[strings.ToLower(row.Captain)] = struct{}{}
		}
		for _, member := range row.Members {
			key := strings.ToLower(member)
			if !ValidUsername(member) {
				errs = append(errs, FieldError{
					Row: row.Line, Field: "member_usernames",
					Message: fmt.Sprintf("成员用户名 %q 不合法：需为 3–32 位字母、数字、下划线或短横线", member),
				})
				continue
			}
			if _, dup := unique[key]; dup {
				errs = append(errs, FieldError{
					Row: row.Line, Field: "member_usernames",
					Message: fmt.Sprintf("成员用户名 %q 在本行重复", member),
				})
				continue
			}
			unique[key] = struct{}{}
		}
		if maxTeamSize > 0 && len(unique) > maxTeamSize {
			errs = append(errs, FieldError{
				Row: row.Line, Field: "member_usernames",
				Message: fmt.Sprintf("队伍人数不能超过 %d 人", maxTeamSize),
			})
		}

		// Usernames are CITEXT in PostgreSQL, so duplicates are detected
		// case-insensitively to match what the database would accept.
		for _, username := range row.usernames() {
			if username == "" {
				continue
			}
			key := strings.ToLower(username)
			prev, dup := seenUsers[key]
			if !dup {
				seenUsers[key] = row.Line
				continue
			}
			field := "member_usernames"
			if strings.EqualFold(username, row.Captain) {
				field = "captain_username"
			}
			errs = append(errs, FieldError{
				Row: row.Line, Field: field,
				Message: fmt.Sprintf("用户名 %q 已在第 %d 行使用", username, prev),
			})
		}
	}
	return errs
}

// Credential is one account sent back to the organizer. Password is only set
// for accounts created by this import; reused accounts get an empty password
// because their real one is unknown to us.
type Credential struct {
	Username string
	Password string
	Team     string
}

// ImportResult summarizes one committed batch. Credentials must be delivered to
// the organizer once and never persisted.
type ImportResult struct {
	Teams       int
	Users       int
	Credentials []Credential
}

// Import creates every team and account of one batch inside a single
// transaction. Any problem rolls the whole batch back, so a bad row never
// leaves half a roster behind. Concurrent imports for the same event serialize
// on an advisory lock keyed by the event id.
func Import(ctx context.Context, pool *pgxpool.Pool, q *db.Queries, eventID int64, rows []ImportRow, maxTeamSize int) (ImportResult, error) {
	if pool == nil || q == nil {
		return ImportResult{}, errors.New("team import requires a database pool")
	}
	if eventID <= 0 {
		return ImportResult{}, errors.New("team import requires a positive event id")
	}
	if len(rows) == 0 {
		return ImportResult{}, &ValidationError{FieldErrors: []FieldError{{Row: 1, Field: "rows", Message: "没有可导入的队伍"}}}
	}
	if len(rows) > MaxImportRows {
		return ImportResult{}, &ValidationError{FieldErrors: []FieldError{{
			Row: 0, Field: "rows", Message: fmt.Sprintf("单次最多导入 %d 支队伍", MaxImportRows),
		}}}
	}
	// Validate before opening the transaction: a malformed batch never writes,
	// and the account cap is what keeps hashing inside the request deadline.
	if n := countImportAccounts(rows); n > MaxImportAccounts {
		return ImportResult{}, &TooManyAccountsError{Accounts: n, Limit: MaxImportAccounts}
	}
	if errs := validateImportRows(rows, maxTeamSize); len(errs) > 0 {
		return ImportResult{}, &ValidationError{FieldErrors: errs}
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return ImportResult{}, fmt.Errorf("begin team import: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// hashtext() folds the event key into the 32-bit advisory lock space; the
	// lock is released when this transaction ends.
	if _, err := tx.Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtext($1))`,
		fmt.Sprintf("%s%d", teamImportLockPrefix, eventID)); err != nil {
		return ImportResult{}, fmt.Errorf("lock event team import: %w", err)
	}
	// Hold the event row for the whole batch so a lifecycle transition cannot
	// interleave: either this import commits first or it observes the new status
	// and aborts without writing.
	var eventStatus string
	if err := tx.QueryRow(ctx, `SELECT status FROM events WHERE id=$1 FOR SHARE`, eventID).Scan(&eventStatus); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ImportResult{}, ErrEventNotEditable
		}
		return ImportResult{}, fmt.Errorf("lock event for import: %w", err)
	}
	if eventStatus != string(event.StatusDraft) && eventStatus != string(event.StatusRegistration) {
		return ImportResult{}, ErrEventNotEditable
	}
	qtx := q.WithTx(tx)

	known, err := resolveImportUsers(ctx, qtx, eventID, rows)
	if err != nil {
		return ImportResult{}, err
	}

	result := ImportResult{Teams: len(rows), Credentials: make([]Credential, 0, len(rows)*2)}
	for _, row := range rows {
		ids := make([]int64, 0, len(row.Members)+1)
		for _, username := range row.usernames() {
			key := strings.ToLower(username)
			if userID, ok := known[key]; ok {
				ids = append(ids, userID)
				result.Credentials = append(result.Credentials, Credential{Username: username, Team: row.TeamName})
				result.Users++
				continue
			}
			userID, password, err := createImportUser(ctx, tx, qtx, username)
			if err != nil {
				return ImportResult{}, err
			}
			known[key] = userID
			ids = append(ids, userID)
			result.Credentials = append(result.Credentials, Credential{Username: username, Password: password, Team: row.TeamName})
			result.Users++
		}

		created, err := createImportTeam(ctx, tx, qtx, db.CreateTeamParams{
			EventID:     eventID,
			Name:        row.TeamName,
			Affiliation: row.Affiliation,
			Status:      "approved",
		})
		if err != nil {
			if uniqueConstraintName(err) == "teams_event_id_name_key" {
				return ImportResult{}, &ValidationError{FieldErrors: []FieldError{{
					Row: row.Line, Field: "team_name", Message: "队名已被使用",
				}}}
			}
			return ImportResult{}, fmt.Errorf("create team %q: %w", row.TeamName, err)
		}
		for i, userID := range ids {
			role := "member"
			if i == 0 {
				role = "captain"
			}
			// event_id always comes from the team row, never from the CSV.
			if err := qtx.AddTeamMember(ctx, db.AddTeamMemberParams{
				TeamID: created.ID, UserID: userID, EventID: created.EventID, Role: role,
			}); err != nil {
				if c := uniqueConstraintName(err); c == "team_members_event_id_user_id_key" || c == "team_members_pkey" {
					return ImportResult{}, &ValidationError{FieldErrors: []FieldError{{
						Row: row.Line, Field: usernameField(i),
						Message: "该用户已加入本赛事其他队伍",
					}}}
				}
				return ImportResult{}, fmt.Errorf("add team member: %w", err)
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return ImportResult{}, fmt.Errorf("commit team import: %w", err)
	}
	return result, nil
}

// resolveImportUsers maps every username of the batch to an existing account
// and rejects the batch when a known user already has a team in this event. It
// only reads, so a rejection writes nothing.
func resolveImportUsers(ctx context.Context, qtx *db.Queries, eventID int64, rows []ImportRow) (map[string]int64, error) {
	known := make(map[string]int64, len(rows)*2)
	checked := make(map[string]bool, len(rows)*2)
	var errs []FieldError

	for _, row := range rows {
		if _, err := qtx.GetTeamByEventAndName(ctx, db.GetTeamByEventAndNameParams{
			EventID: eventID, Name: row.TeamName,
		}); err == nil {
			errs = append(errs, FieldError{Row: row.Line, Field: "team_name", Message: "队名已被使用"})
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("check team name: %w", err)
		}

		for i, username := range row.usernames() {
			key := strings.ToLower(username)
			if !checked[key] {
				checked[key] = true
				user, err := qtx.GetUserByUsername(ctx, username)
				switch {
				case err == nil:
					known[key] = user.ID
				case errors.Is(err, pgx.ErrNoRows):
					// Created during the write phase.
				default:
					return nil, fmt.Errorf("look up user %q: %w", username, err)
				}
			}
			userID, ok := known[key]
			if !ok {
				continue
			}
			if _, err := qtx.GetTeamForUser(ctx, db.GetTeamForUserParams{EventID: eventID, UserID: userID}); err == nil {
				errs = append(errs, FieldError{
					Row: row.Line, Field: usernameField(i),
					Message: fmt.Sprintf("用户 %s 已加入本赛事其他队伍", username),
				})
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return nil, fmt.Errorf("check team membership: %w", err)
			}
		}
	}
	if len(errs) > 0 {
		return nil, &ValidationError{FieldErrors: errs}
	}
	return known, nil
}

// usernameField names the CSV column a username came from: index 0 is the
// captain, everything else is a member.
func usernameField(index int) string {
	if index == 0 {
		return "captain_username"
	}
	return "member_usernames"
}

// createImportUser creates one account with an argon2id hash of a fresh random
// password and returns that password for the one-time credential sheet. The
// insert runs in a savepoint so a CITEXT collision with a concurrent writer can
// be recovered without aborting the batch transaction.
func createImportUser(ctx context.Context, tx pgx.Tx, qtx *db.Queries, username string) (int64, string, error) {
	password, err := CredentialPassword()
	if err != nil {
		return 0, "", fmt.Errorf("generate credential password: %w", err)
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return 0, "", fmt.Errorf("hash credential password: %w", err)
	}

	sub, err := tx.Begin(ctx)
	if err != nil {
		return 0, "", fmt.Errorf("begin user savepoint: %w", err)
	}
	user, err := qtx.WithTx(sub).CreateUser(ctx, db.CreateUserParams{
		Username: username, PasswordHash: hash, GlobalRole: "user",
	})
	if err != nil {
		_ = sub.Rollback(ctx)
		if uniqueConstraintName(err) != "users_username_key" {
			return 0, "", fmt.Errorf("create user %q: %w", username, err)
		}
		// Another event's import or a self-registration won the race; reuse the
		// account and return no password for it.
		existing, loadErr := qtx.GetUserByUsername(ctx, username)
		if loadErr != nil {
			return 0, "", fmt.Errorf("reload existing user %q: %w", username, loadErr)
		}
		return existing.ID, "", nil
	}
	if err := sub.Commit(ctx); err != nil {
		return 0, "", fmt.Errorf("release user savepoint: %w", err)
	}
	return user.ID, password, nil
}

// createImportTeam inserts an approved team, retrying a 64-bit invite-code
// collision through a savepoint instead of abandoning the whole batch.
func createImportTeam(ctx context.Context, tx pgx.Tx, qtx *db.Queries, params db.CreateTeamParams) (db.Team, error) {
	var lastErr error
	for attempt := 0; attempt < importInviteCodeAttempts; attempt++ {
		code, err := NewInviteCode()
		if err != nil {
			return db.Team{}, err
		}
		params.InviteCode = code

		sub, err := tx.Begin(ctx)
		if err != nil {
			return db.Team{}, fmt.Errorf("begin team savepoint: %w", err)
		}
		created, err := qtx.WithTx(sub).CreateTeam(ctx, params)
		if err == nil {
			if err := sub.Commit(ctx); err != nil {
				return db.Team{}, fmt.Errorf("release team savepoint: %w", err)
			}
			return created, nil
		}
		_ = sub.Rollback(ctx)
		if uniqueConstraintName(err) != "teams_invite_code_key" {
			return db.Team{}, err
		}
		lastErr = err
	}
	return db.Team{}, fmt.Errorf("invite code collision limit reached: %w", lastErr)
}

func uniqueConstraintName(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return pgErr.ConstraintName
	}
	return ""
}

// CredentialsCSV renders the one-time credential sheet:
// username,password,team; one line per user, existing users with an empty
// password. The bytes are the only place these passwords ever exist outside
// memory, so callers must not log or store them.
func CredentialsCSV(credentials []Credential) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.Write([]string{"username", "password", "team"}); err != nil {
		return nil, err
	}
	for _, c := range credentials {
		if err := w.Write([]string{c.Username, c.Password, c.Team}); err != nil {
			return nil, err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
