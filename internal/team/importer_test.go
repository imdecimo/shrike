package team

import (
	"context"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/auth"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func requireValidationError(t *testing.T, err error, row int, field string) {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil, want validation error at row %d field %s", row, field)
	}
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("error type = %T (%v), want *ValidationError", err, err)
	}
	for _, fe := range ve.FieldErrors {
		if fe.Row == row && fe.Field == field {
			return
		}
	}
	t.Fatalf("field errors = %+v, want row %d field %s", ve.FieldErrors, row, field)
}

func TestImportParseCSV(t *testing.T) {
	const body = "team_name,affiliation,captain_username,member_usernames\n" +
		"Blue Team,CS,alice,bob;carol\n" +
		"  Red Team  , ,dave,\n"
	rows, err := ParseCSV(strings.NewReader(body), 4)
	if err != nil {
		t.Fatalf("ParseCSV: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	blue, red := rows[0], rows[1]
	if blue.Line != 2 || blue.TeamName != "Blue Team" || blue.Affiliation != "CS" || blue.Captain != "alice" {
		t.Fatalf("blue row = %+v", blue)
	}
	if len(blue.Members) != 2 || blue.Members[0] != "bob" || blue.Members[1] != "carol" {
		t.Fatalf("blue members = %v, want [bob carol]", blue.Members)
	}
	if red.Line != 3 || red.TeamName != "Red Team" || red.Affiliation != "" || red.Captain != "dave" {
		t.Fatalf("red row = %+v", red)
	}
	if len(red.Members) != 0 {
		t.Fatalf("red members = %v, want empty", red.Members)
	}

	// A UTF-8 BOM and padded header cells are tolerated; trailing semicolons are
	// simply empty member slots.
	bom := "\ufeffteam_name, affiliation, captain_username, member_usernames\nAlpha,CS,eve,frank;\n"
	rows, err = ParseCSV(strings.NewReader(bom), 4)
	if err != nil {
		t.Fatalf("ParseCSV with BOM: %v", err)
	}
	if len(rows) != 1 || len(rows[0].Members) != 1 || rows[0].Members[0] != "frank" {
		t.Fatalf("BOM rows = %+v", rows)
	}
}

func TestImportParseCSVErrors(t *testing.T) {
	const header = "team_name,affiliation,captain_username,member_usernames\n"
	cases := []struct {
		name      string
		body      string
		maxSize   int
		wantRow   int
		wantField string
	}{
		{
			name:      "empty body",
			body:      "",
			maxSize:   4,
			wantRow:   1,
			wantField: "header",
		},
		{
			name:      "wrong header",
			body:      "name,affiliation,captain_username,member_usernames\nAlpha,CS,alice,\n",
			maxSize:   4,
			wantRow:   1,
			wantField: "header",
		},
		{
			name:      "reordered header",
			body:      "affiliation,team_name,captain_username,member_usernames\nCS,Alpha,alice,\n",
			maxSize:   4,
			wantRow:   1,
			wantField: "header",
		},
		{
			name:      "header only",
			body:      header,
			maxSize:   4,
			wantRow:   1,
			wantField: "rows",
		},
		{
			name:      "team name too short",
			body:      header + "A,CS,alice,\n",
			maxSize:   4,
			wantRow:   2,
			wantField: "team_name",
		},
		{
			name:      "affiliation too long",
			body:      header + "Alpha," + strings.Repeat("单", 129) + ",alice,\n",
			maxSize:   4,
			wantRow:   2,
			wantField: "affiliation",
		},
		{
			name:      "missing captain",
			body:      header + "Alpha,CS,,\n",
			maxSize:   4,
			wantRow:   2,
			wantField: "captain_username",
		},
		{
			name:      "invalid captain",
			body:      header + "Alpha,CS,al ice,\n",
			maxSize:   4,
			wantRow:   2,
			wantField: "captain_username",
		},
		{
			name:      "invalid member",
			body:      header + "Alpha,CS,alice,bob;bad member\n",
			maxSize:   4,
			wantRow:   2,
			wantField: "member_usernames",
		},
		{
			name:      "duplicate member in row",
			body:      header + "Alpha,CS,alice,bob;bob\n",
			maxSize:   4,
			wantRow:   2,
			wantField: "member_usernames",
		},
		{
			name:      "captain repeated as member",
			body:      header + "Alpha,CS,alice,bob;alice\n",
			maxSize:   4,
			wantRow:   2,
			wantField: "member_usernames",
		},
		{
			name:      "team too large",
			body:      header + "Alpha,CS,alice,bob;carol\n",
			maxSize:   2,
			wantRow:   2,
			wantField: "member_usernames",
		},
		{
			name:      "duplicate team name",
			body:      header + "Alpha,CS,alice,\nAlpha,EE,bob,\n",
			maxSize:   4,
			wantRow:   3,
			wantField: "team_name",
		},
		{
			name:      "duplicate username across teams",
			body:      header + "Alpha,CS,alice,\nBravo,CS,Alice,\n",
			maxSize:   4,
			wantRow:   3,
			wantField: "captain_username",
		},
		{
			name:      "wrong column count",
			body:      header + "Alpha,CS,alice\n",
			maxSize:   4,
			wantRow:   2,
			wantField: "row",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := ParseCSV(strings.NewReader(tc.body), tc.maxSize)
			if rows != nil {
				t.Fatalf("rows = %+v, want nil on error", rows)
			}
			requireValidationError(t, err, tc.wantRow, tc.wantField)
		})
	}
}

func TestImportParseCSVRowLimit(t *testing.T) {
	var b strings.Builder
	b.WriteString("team_name,affiliation,captain_username,member_usernames\n")
	for i := 0; i <= MaxImportRows; i++ {
		fmt.Fprintf(&b, "Team %03d,CS,user%03d,\n", i, i)
	}
	rows, err := ParseCSV(strings.NewReader(b.String()), 4)
	if rows != nil {
		t.Fatalf("rows = %d, want nil", len(rows))
	}
	requireValidationError(t, err, MaxImportRows+2, "rows")
}

// importAccountsCSV builds one row per username, each with its own team.
func importAccountsCSV(n int) string {
	var b strings.Builder
	b.WriteString("team_name,affiliation,captain_username,member_usernames\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "Team %03d,CS,user%03d,\n", i, i)
	}
	return b.String()
}

func TestImportParseCSVAccountLimit(t *testing.T) {
	// The documented 500-row cap alone does not bound request work (rows may
	// reuse existing accounts); the 200-account cap does. It must trip before
	// any argon2 hashing or database access.
	rows, err := ParseCSV(strings.NewReader(importAccountsCSV(MaxImportAccounts)), 4)
	if err != nil {
		t.Fatalf("ParseCSV at account limit: %v", err)
	}
	if len(rows) != MaxImportAccounts {
		t.Fatalf("rows = %d, want %d", len(rows), MaxImportAccounts)
	}

	rows, err = ParseCSV(strings.NewReader(importAccountsCSV(MaxImportAccounts+1)), 4)
	if rows != nil {
		t.Fatalf("rows = %d, want nil", len(rows))
	}
	var tooMany *TooManyAccountsError
	if !errors.As(err, &tooMany) {
		t.Fatalf("error = %v (%T), want *TooManyAccountsError", err, err)
	}
	if tooMany.Limit != MaxImportAccounts || tooMany.Accounts != MaxImportAccounts+1 {
		t.Fatalf("error = %+v, want limit %d accounts %d", tooMany, MaxImportAccounts, MaxImportAccounts+1)
	}
	if !strings.Contains(err.Error(), fmt.Sprint(MaxImportAccounts)) {
		t.Fatalf("message %q does not state the limit", err)
	}
}

func TestImportRejectsTooManyAccountsBeforeWriting(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	eventID := importTestEvent(t, pool, "Import Cup")
	usersBefore := countRows(t, pool, `SELECT count(*) FROM users`)

	// Rows built by hand skip ParseCSV, so Import must enforce the cap itself
	// before hashing anything.
	rows := make([]ImportRow, 0, MaxImportAccounts+1)
	for i := 0; i <= MaxImportAccounts; i++ {
		rows = append(rows, ImportRow{
			Line: i + 2, TeamName: fmt.Sprintf("Team %03d", i), Captain: fmt.Sprintf("user%03d", i),
		})
	}
	start := time.Now()
	_, err := Import(ctx, pool, q, eventID, rows, 4)
	elapsed := time.Since(start)
	var tooMany *TooManyAccountsError
	if !errors.As(err, &tooMany) {
		t.Fatalf("error = %v (%T), want *TooManyAccountsError", err, err)
	}
	// 201 argon2id hashes would take seconds; the rejection must never get there.
	if elapsed > 2*time.Second {
		t.Fatalf("rejection took %v, want no hashing", elapsed)
	}
	if got := countRows(t, pool, `SELECT count(*) FROM users`); got != usersBefore {
		t.Fatalf("users = %d, want %d", got, usersBefore)
	}
	if got := countRows(t, pool, `SELECT count(*) FROM teams WHERE event_id=$1`, eventID); got != 0 {
		t.Fatalf("teams = %d, want 0", got)
	}
}

func TestImportCredentialsCSV(t *testing.T) {
	creds := []Credential{
		{Username: "alice", Password: "", Team: "Blue Team"},
		{Username: "bob", Password: "0123456789abcdef", Team: "Red, Inc."},
	}
	raw, err := CredentialsCSV(creds)
	if err != nil {
		t.Fatalf("CredentialsCSV: %v", err)
	}
	records, err := csv.NewReader(strings.NewReader(string(raw))).ReadAll()
	if err != nil {
		t.Fatalf("parse credentials csv: %v body = %q", err, raw)
	}
	if len(records) != 3 {
		t.Fatalf("records = %v, want header + 2 rows", records)
	}
	if got := strings.Join(records[0], ","); got != "username,password,team" {
		t.Fatalf("header = %q", got)
	}
	if got := records[1]; got[0] != "alice" || got[1] != "" || got[2] != "Blue Team" {
		t.Fatalf("existing-user row = %v", got)
	}
	if got := records[2]; got[0] != "bob" || got[1] != "0123456789abcdef" || got[2] != "Red, Inc." {
		t.Fatalf("new-user row = %v", got)
	}
	if !strings.Contains(string(raw), `"Red, Inc."`) {
		t.Fatalf("csv does not quote the comma-containing team name: %q", raw)
	}
}

// importTestEvent inserts an event row and returns its id.
func importTestEvent(t *testing.T, pool *pgxpool.Pool, name string) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO events (name, screen_token) VALUES ($1, 'tok') RETURNING id`, name).Scan(&id); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	return id
}

func countRows(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	return n
}

func TestImportCreatesTeamsAndCredentials(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	eventID := importTestEvent(t, pool, "Import Cup")

	alice, err := q.CreateUser(ctx, db.CreateUserParams{Username: "alice", PasswordHash: "existing-hash", GlobalRole: "user"})
	if err != nil {
		t.Fatalf("CreateUser alice: %v", err)
	}

	const body = "team_name,affiliation,captain_username,member_usernames\n" +
		"Blue Team,CS,alice,bob;carol\n" +
		"Red Team,EE,dave,\n"
	rows, err := ParseCSV(strings.NewReader(body), 4)
	if err != nil {
		t.Fatalf("ParseCSV: %v", err)
	}
	result, err := Import(ctx, pool, q, eventID, rows, 4)
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if result.Teams != 2 || result.Users != 4 {
		t.Fatalf("result = %+v, want 2 teams / 4 users", result)
	}
	if len(result.Credentials) != 4 {
		t.Fatalf("credentials = %+v, want 4 entries", result.Credentials)
	}

	passwords := map[string]string{}
	for _, c := range result.Credentials {
		passwords[c.Username] = c.Password
	}
	if pw, ok := passwords["alice"]; !ok || pw != "" {
		t.Fatalf("alice credential = %q (present=%v), want empty password for existing user", pw, ok)
	}
	for _, username := range []string{"bob", "carol", "dave"} {
		pw := passwords[username]
		if len(pw) != 16 {
			t.Fatalf("%s password = %q, want 16 chars", username, pw)
		}
		if _, err := hex.DecodeString(pw); err != nil {
			t.Fatalf("%s password is not hex: %v", username, err)
		}
	}

	// Teams: approved, per-event names, distinct 16-hex invite codes.
	teams, err := q.ListTeamsByEvent(ctx, eventID)
	if err != nil {
		t.Fatalf("ListTeamsByEvent: %v", err)
	}
	if len(teams) != 2 {
		t.Fatalf("teams = %d, want 2", len(teams))
	}
	codes := map[string]bool{}
	for _, tm := range teams {
		if tm.Status != "approved" {
			t.Fatalf("team %q status = %q, want approved", tm.Name, tm.Status)
		}
		if len(tm.InviteCode) != 16 {
			t.Fatalf("team %q invite code = %q", tm.Name, tm.InviteCode)
		}
		if _, err := hex.DecodeString(tm.InviteCode); err != nil {
			t.Fatalf("invite code %q is not hex: %v", tm.InviteCode, err)
		}
		if codes[tm.InviteCode] {
			t.Fatalf("duplicate invite code %q", tm.InviteCode)
		}
		codes[tm.InviteCode] = true
	}

	// Memberships, including event_id sourced from the team row, and the one
	// team per event rule.
	blue := ""
	for _, tm := range teams {
		if tm.Name == "Blue Team" {
			blue = tm.Name
		}
	}
	if blue == "" {
		t.Fatal("Blue Team not created")
	}
	roles := map[string]string{}
	mrows, err := pool.Query(ctx,
		`SELECT u.username, m.role, m.event_id FROM team_members m
		   JOIN users u ON u.id=m.user_id
		   JOIN teams t ON t.id=m.team_id
		  WHERE t.event_id=$1`, eventID)
	if err != nil {
		t.Fatalf("query memberships: %v", err)
	}
	defer mrows.Close()
	for mrows.Next() {
		var username, role string
		var evID int64
		if err := mrows.Scan(&username, &role, &evID); err != nil {
			t.Fatalf("scan membership: %v", err)
		}
		roles[username] = role
		if evID != eventID {
			t.Fatalf("membership event_id = %d, want %d", evID, eventID)
		}
	}
	want := map[string]string{"alice": "captain", "bob": "member", "carol": "member", "dave": "captain"}
	for username, role := range want {
		if roles[username] != role {
			t.Fatalf("membership roles = %v, want %v", roles, want)
		}
	}

	// The handed-out passwords really open the created accounts.
	for _, username := range []string{"bob", "carol", "dave"} {
		u, err := q.GetUserByUsername(ctx, username)
		if err != nil {
			t.Fatalf("GetUserByUsername %s: %v", username, err)
		}
		ok, err := auth.VerifyPassword(u.PasswordHash, passwords[username])
		if err != nil || !ok {
			t.Fatalf("password for %s does not verify: ok=%v err=%v", username, ok, err)
		}
		if u.GlobalRole != "user" {
			t.Fatalf("%s global_role = %q, want user", username, u.GlobalRole)
		}
	}
	// The pre-existing account keeps its old hash.
	reloaded, err := q.GetUserByUsername(ctx, "alice")
	if err != nil {
		t.Fatalf("GetUserByUsername alice: %v", err)
	}
	if reloaded.ID != alice.ID || reloaded.PasswordHash != "existing-hash" {
		t.Fatalf("alice = %+v, want untouched password hash", reloaded)
	}
}

func TestImportRollsBackOnExistingTeamName(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	eventID := importTestEvent(t, pool, "Import Cup")
	if _, err := q.CreateTeam(ctx, db.CreateTeamParams{
		EventID: eventID, Name: "Blue Team", InviteCode: "aaaabbbbccccdddd", Status: "approved",
	}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	usersBefore := countRows(t, pool, `SELECT count(*) FROM users`)

	const body = "team_name,affiliation,captain_username,member_usernames\n" +
		"Alpha,CS,alice,\n" +
		"Blue Team,CS,bob,\n"
	rows, err := ParseCSV(strings.NewReader(body), 4)
	if err != nil {
		t.Fatalf("ParseCSV: %v", err)
	}
	if _, err := Import(ctx, pool, q, eventID, rows, 4); err == nil {
		t.Fatal("Import succeeded, want existing-team-name error")
	} else {
		requireValidationError(t, err, 3, "team_name")
	}
	if got := countRows(t, pool, `SELECT count(*) FROM teams WHERE event_id=$1`, eventID); got != 1 {
		t.Fatalf("teams = %d, want 1 (no partial import)", got)
	}
	if got := countRows(t, pool, `SELECT count(*) FROM users`); got != usersBefore {
		t.Fatalf("users = %d, want %d (no accounts created)", got, usersBefore)
	}
}

func TestImportRollsBackOnUserInTeam(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	eventID := importTestEvent(t, pool, "Import Cup")
	alice, err := q.CreateUser(ctx, db.CreateUserParams{Username: "alice", PasswordHash: "h", GlobalRole: "user"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	existing, err := q.CreateTeam(ctx, db.CreateTeamParams{
		EventID: eventID, Name: "Blue Team", InviteCode: "aaaabbbbccccdddd", Status: "approved",
	})
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if err := q.AddTeamMember(ctx, db.AddTeamMemberParams{
		TeamID: existing.ID, UserID: alice.ID, EventID: eventID, Role: "captain",
	}); err != nil {
		t.Fatalf("AddTeamMember: %v", err)
	}
	usersBefore := countRows(t, pool, `SELECT count(*) FROM users`)

	const body = "team_name,affiliation,captain_username,member_usernames\n" +
		"Alpha,CS,alice,\n"
	rows, err := ParseCSV(strings.NewReader(body), 4)
	if err != nil {
		t.Fatalf("ParseCSV: %v", err)
	}
	if _, err := Import(ctx, pool, q, eventID, rows, 4); err == nil {
		t.Fatal("Import succeeded, want already-in-team error")
	} else {
		requireValidationError(t, err, 2, "captain_username")
	}
	if got := countRows(t, pool, `SELECT count(*) FROM teams WHERE event_id=$1`, eventID); got != 1 {
		t.Fatalf("teams = %d, want 1", got)
	}
	if got := countRows(t, pool, `SELECT count(*) FROM users`); got != usersBefore {
		t.Fatalf("users = %d, want %d", got, usersBefore)
	}
}

func TestImportRejectsDuplicateRowsBeforeWriting(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	eventID := importTestEvent(t, pool, "Import Cup")
	usersBefore := countRows(t, pool, `SELECT count(*) FROM users`)

	// Import revalidates even when callers bypass ParseCSV.
	rows := []ImportRow{
		{Line: 2, TeamName: "Alpha", Captain: "alice", Members: []string{"bob"}},
		{Line: 3, TeamName: "Bravo", Captain: "bob"},
	}
	if _, err := Import(ctx, pool, q, eventID, rows, 4); err == nil {
		t.Fatal("Import accepted a username used twice")
	} else {
		requireValidationError(t, err, 3, "captain_username")
	}
	rows = []ImportRow{
		{Line: 2, TeamName: "Alpha", Captain: "alice"},
		{Line: 3, TeamName: "Alpha", Captain: "bob"},
	}
	if _, err := Import(ctx, pool, q, eventID, rows, 4); err == nil {
		t.Fatal("Import accepted a duplicated team name")
	} else {
		requireValidationError(t, err, 3, "team_name")
	}
	rows = []ImportRow{{Line: 2, TeamName: "Alpha", Captain: "alice", Members: []string{"bob", "carol"}}}
	if _, err := Import(ctx, pool, q, eventID, rows, 2); err == nil {
		t.Fatal("Import accepted a team over max_team_size")
	} else {
		requireValidationError(t, err, 2, "member_usernames")
	}
	if got := countRows(t, pool, `SELECT count(*) FROM users`); got != usersBefore {
		t.Fatalf("users = %d, want %d", got, usersBefore)
	}
	if got := countRows(t, pool, `SELECT count(*) FROM teams WHERE event_id=$1`, eventID); got != 0 {
		t.Fatalf("teams = %d, want 0", got)
	}
}

func TestImportConcurrentSameCSVImportsOnce(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	eventID := importTestEvent(t, pool, "Import Cup")

	const body = "team_name,affiliation,captain_username,member_usernames\n" +
		"Blue Team,CS,alice,bob\n" +
		"Red Team,EE,carol,\n"
	rows, err := ParseCSV(strings.NewReader(body), 4)
	if err != nil {
		t.Fatalf("ParseCSV: %v", err)
	}

	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = Import(ctx, pool, q, eventID, rows, 4)
		}(i)
	}
	wg.Wait()

	successes := 0
	for _, err := range errs {
		if err == nil {
			successes++
			continue
		}
		var ve *ValidationError
		if !errors.As(err, &ve) {
			t.Fatalf("concurrent import error = %v, want validation error", err)
		}
	}
	if successes != 1 {
		t.Fatalf("successful imports = %d, want exactly 1", successes)
	}
	if got := countRows(t, pool, `SELECT count(*) FROM teams WHERE event_id=$1`, eventID); got != 2 {
		t.Fatalf("teams = %d, want 2", got)
	}
	if got := countRows(t, pool, `SELECT count(*) FROM users`); got != 3 {
		t.Fatalf("users = %d, want 3", got)
	}
}

func TestImportRefusesEventPastRegistration(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	eventID := importTestEvent(t, pool, "Frozen Cup")
	if _, err := pool.Exec(ctx, `UPDATE events SET status='ready' WHERE id=$1`, eventID); err != nil {
		t.Fatalf("force ready: %v", err)
	}
	rows, err := ParseCSV(strings.NewReader(
		"team_name,affiliation,captain_username,member_usernames\nAlpha,CS,alice,\n"), 4)
	if err != nil {
		t.Fatalf("ParseCSV: %v", err)
	}
	// The status guard must run inside the import transaction, so a batch that
	// reaches a ready event writes nothing at all.
	if _, err := Import(ctx, pool, q, eventID, rows, 4); !errors.Is(err, ErrEventNotEditable) {
		t.Fatalf("Import error = %v, want ErrEventNotEditable", err)
	}
	if got := countRows(t, pool, `SELECT count(*) FROM teams WHERE event_id=$1`, eventID); got != 0 {
		t.Fatalf("teams = %d, want 0", got)
	}
	if got := countRows(t, pool, `SELECT count(*) FROM users WHERE username='alice'`); got != 0 {
		t.Fatalf("users = %d, want 0", got)
	}
}
