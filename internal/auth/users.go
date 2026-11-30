// Package auth signs people in (Plex, Audiobookshelf or a local password),
// keeps their sessions, and guards the API.
package auth

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/jbuxxy/llibro/internal/plex"
	"github.com/jbuxxy/llibro/internal/store"
)

type User struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	Email       string `json:"email,omitempty"`
	Thumb       string `json:"thumb,omitempty"`
	Provider    string `json:"provider"` // plex | abs | local
	Role        string `json:"role"`     // admin | user
	AutoApprove bool   `json:"autoApprove"`
	Disabled    bool   `json:"disabled"`
	// RequestLimit: nil = the default allowance, 0 = unlimited, N = N per window.
	RequestLimit *int `json:"requestLimit"`
}

func (u User) Admin() bool { return u.Role == "admin" }

const (
	userCols  = "id, username, email, thumb, provider, role, auto_approve, disabled, request_limit"
	userColsU = "u.id, u.username, u.email, u.thumb, u.provider, u.role, u.auto_approve, u.disabled, u.request_limit"
)

// scanUser reads userCols, then any extra columns into extra.
func scanUser(row interface{ Scan(...any) error }, extra ...any) (User, error) {
	var u User
	var auto, dis int
	var limit sql.NullInt64
	err := row.Scan(append([]any{&u.ID, &u.Username, &u.Email, &u.Thumb, &u.Provider, &u.Role, &auto, &dis, &limit}, extra...)...)
	u.AutoApprove, u.Disabled = auto != 0, dis != 0
	if limit.Valid {
		n := int(limit.Int64)
		u.RequestLimit = &n
	}
	return u, err
}

var ErrNoUser = errors.New("no such user")

func UserByID(ctx context.Context, db *store.DB, id int64) (User, error) {
	u, err := scanUser(db.QueryRow(ctx, "SELECT "+userCols+" FROM users WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return u, ErrNoUser
	}
	return u, err
}

func ListUsers(ctx context.Context, db *store.DB) ([]User, error) {
	rows, err := db.Query(ctx, "SELECT "+userCols+" FROM users ORDER BY role, username")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// AdminExists reports whether anyone can administer this install yet.
func AdminExists(ctx context.Context, db *store.DB) (bool, error) {
	var n int
	err := db.QueryRow(ctx, "SELECT count(*) FROM users WHERE role = 'admin' AND disabled = 0").Scan(&n)
	return n > 0, err
}

// upsertExternal creates or refreshes a user signing in through Plex or ABS,
// keyed by that provider's account id. Role is only set on creation, except
// that promote=true always makes them admin (the Plex server owner).
func upsertExternal(ctx context.Context, db *store.DB, provider, col string, extID any, username, email, thumb, newRole string, promote bool) (User, error) {
	var id int64
	err := db.QueryRow(ctx, "SELECT id FROM users WHERE "+col+" = ?", extID).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		err = db.QueryRow(ctx, `INSERT INTO users (username, email, thumb, provider, role, `+col+`, plex_owner, last_login_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
			username, email, thumb, provider, newRole, extID, store.Bool(promote && provider == "plex"), nowText()).Scan(&id)
		if err != nil {
			return User{}, err
		}
	case err != nil:
		return User{}, err
	default:
		q := "UPDATE users SET username = ?, email = ?, thumb = ?, last_login_at = ?"
		if promote {
			q += ", role = 'admin', plex_owner = 1"
		}
		if _, err := db.Exec(ctx, q+" WHERE id = ?", username, email, thumb, nowText(), id); err != nil {
			return User{}, err
		}
	}
	return UserByID(ctx, db, id)
}

// linkPlex attaches a Plex account to an existing user (the server owner),
// so signing in with Plex later reaches the same account.
func linkPlex(ctx context.Context, db *store.DB, userID int64, a plex.Account) error {
	var other int64
	err := db.QueryRow(ctx, "SELECT id FROM users WHERE plex_id = ?", a.ID).Scan(&other)
	if err == nil && other != userID {
		return errors.New("that Plex account already has its own Llibro user")
	}
	_, err = db.Exec(ctx, "UPDATE users SET plex_id = ?, plex_owner = 1, thumb = CASE WHEN thumb = '' THEN ? ELSE thumb END WHERE id = ?",
		a.ID, a.Thumb, userID)
	return err
}

// CreateLocal adds a username/password account.
func CreateLocal(ctx context.Context, db *store.DB, username, password, role string) (User, error) {
	username = strings.TrimSpace(username)
	if len(username) < 2 || len(username) > 64 {
		return User{}, errors.New("username must be 2–64 characters")
	}
	if role != "admin" {
		role = "user"
	}
	hash, err := HashPassword(password)
	if err != nil {
		return User{}, err
	}
	var id int64
	err = db.QueryRow(ctx, `INSERT INTO users (username, provider, role, local_name, password_hash)
		VALUES (?, 'local', ?, ?, ?) RETURNING id`, username, role, strings.ToLower(username), hash).Scan(&id)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return User{}, errors.New("that username is taken")
		}
		return User{}, err
	}
	return UserByID(ctx, db, id)
}

func checkLocal(ctx context.Context, db *store.DB, username, password string) (User, bool) {
	var id int64
	var hash string
	err := db.QueryRow(ctx, "SELECT id, password_hash FROM users WHERE local_name = ? AND disabled = 0",
		strings.ToLower(strings.TrimSpace(username))).Scan(&id, &hash)
	if err != nil {
		// Spend the same time as a real check so usernames can't be probed.
		CheckPassword(dummyHash, password)
		return User{}, false
	}
	if !CheckPassword(hash, password) {
		return User{}, false
	}
	db.Exec(ctx, "UPDATE users SET last_login_at = ? WHERE id = ?", nowText(), id)
	u, err := UserByID(ctx, db, id)
	return u, err == nil
}

var dummyHash, _ = HashPassword("not-a-real-password")

// UpdateUser changes role, auto-approve and disabled. It refuses to leave the
// install without an active admin.
func UpdateUser(ctx context.Context, db *store.DB, id int64, role string, autoApprove, disabled bool, requestLimit *int) error {
	if requestLimit != nil && *requestLimit < 0 {
		return errors.New("the request limit can't be negative")
	}
	if role != "admin" {
		role = "user"
	}
	return db.InTx(ctx, store.LockUsers, func(tx *store.Tx) error {
		var limit any
		if requestLimit != nil {
			limit = *requestLimit
		}
		if _, err := tx.Exec(ctx, "UPDATE users SET role = ?, auto_approve = ?, disabled = ?, request_limit = ? WHERE id = ?",
			role, store.Bool(autoApprove), store.Bool(disabled), limit, id); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM users WHERE role = 'admin' AND disabled = 0").Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return errors.New("at least one active admin is required")
		}
		if disabled {
			_, err := tx.Exec(ctx, "DELETE FROM sessions WHERE user_id = ?", id)
			return err
		}
		return nil
	})
}
