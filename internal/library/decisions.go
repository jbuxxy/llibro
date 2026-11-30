package library

import (
	"context"
	"time"

	"github.com/jbuxxy/llibro/internal/store"
)

// Decision asks the admin whether to keep a library copy that isn't the
// version that was asked for.
type Decision struct {
	ID        int64  `json:"id"`
	BookID    int64  `json:"bookId"`
	RequestID int64  `json:"requestId,omitempty"`
	Folder    string `json:"folder"`
	Reason    string `json:"reason"`
	Kind      string `json:"kind,omitempty"` // Decision* below
	CreatedAt int64  `json:"createdAt"`
}

// What a question is about.
const (
	DecisionLength       = "length"        // a copy that doesn't match; the wanted version is on its way
	DecisionWrongVersion = "wrong-version" // a download that was another version
	DecisionExtra        = "extra"         // a book that came along in a collection
)

// AddDecision records a question about folder (one open question per folder).
func AddDecision(ctx context.Context, db *store.DB, bookID, requestID int64, folder, kind, reason string) error {
	var n int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM decisions WHERE folder = ? AND resolved_at = 0", folder).Scan(&n); err != nil || n > 0 {
		return err
	}
	var req any
	if requestID != 0 {
		req = requestID
	}
	_, err := db.Exec(ctx, "INSERT INTO decisions (book_id, request_id, folder, kind, reason, created_at) VALUES (?, ?, ?, ?, ?, ?)",
		bookID, req, folder, kind, reason, time.Now().Unix())
	return err
}

// OpenDecisions lists unanswered questions ready to ask, oldest first. A
// question tied to a request waits until that request's copy is in the
// library: "keep this one as well?" means nothing before there's another.
func OpenDecisions(ctx context.Context, db *store.DB) ([]Decision, error) {
	rows, err := db.Query(ctx, `SELECT dc.id, COALESCE(dc.book_id, 0), COALESCE(dc.request_id, 0), dc.folder, dc.reason, dc.created_at, dc.kind
		FROM decisions dc LEFT JOIN requests r ON r.id = dc.request_id
		WHERE dc.resolved_at = 0 AND (dc.request_id IS NULL OR r.status = 'available') ORDER BY dc.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Decision{}
	for rows.Next() {
		var d Decision
		if err := rows.Scan(&d.ID, &d.BookID, &d.RequestID, &d.Folder, &d.Reason, &d.CreatedAt, &d.Kind); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// GetDecision returns one open question.
func GetDecision(ctx context.Context, db *store.DB, id int64) (Decision, error) {
	var d Decision
	err := db.QueryRow(ctx, "SELECT id, COALESCE(book_id, 0), COALESCE(request_id, 0), folder, reason, created_at, kind FROM decisions WHERE id = ? AND resolved_at = 0", id).
		Scan(&d.ID, &d.BookID, &d.RequestID, &d.Folder, &d.Reason, &d.CreatedAt, &d.Kind)
	return d, err
}

// ResolveDecision closes a question.
func ResolveDecision(ctx context.Context, db *store.DB, id int64) error {
	_, err := db.Exec(ctx, "UPDATE decisions SET resolved_at = ? WHERE id = ?", time.Now().Unix(), id)
	return err
}

// HasOpenDecision reports whether folder has an unanswered question.
func HasOpenDecision(ctx context.Context, db *store.DB, folder string) bool {
	var n int
	db.QueryRow(ctx, "SELECT count(*) FROM decisions WHERE folder = ? AND resolved_at = 0", folder).Scan(&n)
	return n > 0
}
