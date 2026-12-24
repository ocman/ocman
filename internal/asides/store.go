package asides

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/ocman/ocman/internal/state"
)

var Schema = state.ModuleSchema{Module: "asides", Tables: []string{"aside", "aside_exchange", "aside_helper"}, Migrations: []func(*sql.Tx) error{func(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE aside (
 root TEXT NOT NULL, number INTEGER NOT NULL, asked_at INTEGER NOT NULL, dismissed INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(root,number)) WITHOUT ROWID;
 CREATE TABLE aside_exchange (
 root TEXT NOT NULL, number INTEGER NOT NULL, id INTEGER NOT NULL, question TEXT NOT NULL, answer TEXT NOT NULL DEFAULT '',
 status TEXT NOT NULL CHECK(status IN ('answering','answered','failed')), error TEXT NOT NULL DEFAULT '',
 helper_id TEXT NOT NULL, asked_at INTEGER NOT NULL, finished_at INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(root,number,id), FOREIGN KEY(root,number) REFERENCES aside(root,number) ON DELETE CASCADE);
 CREATE INDEX aside_exchange_answering ON aside_exchange(status) WHERE status='answering';
 CREATE TABLE aside_helper (id TEXT PRIMARY KEY NOT NULL, platform TEXT NOT NULL) WITHOUT ROWID`)
	return err
}, func(tx *sql.Tx) error {
	_, err := tx.Exec(`ALTER TABLE aside ADD COLUMN shared_through INTEGER NOT NULL DEFAULT 0`)
	return err
}}}

const (
	// maxListed bounds one conversation's list to its most recently used asides.
	maxListed = 200
	// maxListBytes bounds their text. JSON escaping can grow text sixfold and a
	// remote reply may hold 4 MiB.
	maxListBytes = 600_000
)

type store struct{ db *state.DB }

// key names one helper run's row.
type key struct {
	root       string
	number, id int
	helper     string
}

// list returns the limit most recently used asides plus include, in the order they
// were asked. A reply makes an old aside recent again, so its card stays while it
// runs and after. Past maxListBytes it drops the least recent text first, but
// never an exchange that is still running.
// Exchange IDs count from 1, so a first ID above 1 tells how many are missing.
func (s store) list(ctx context.Context, root string, limit, include int) ([]Aside, error) {
	rows, err := s.db.ReadOnlySQL().QueryContext(ctx, `WITH recent AS (
 SELECT number,row_number() OVER (ORDER BY number=?2,max(status='answering') DESC,max(asked_at) DESC,number DESC) AS place
 FROM aside_exchange WHERE root=?1 GROUP BY number)
 SELECT number,aside_asked_at,dismissed,shared_through,id,question,answer,status,error,asked_at,finished_at FROM (
 SELECT a.number,a.asked_at AS aside_asked_at,a.dismissed,a.shared_through,e.id,e.question,e.answer,e.status,e.error,e.asked_at,e.finished_at,
 sum(200+length(CAST(e.question AS BLOB))+length(CAST(e.answer AS BLOB)))
  OVER (ORDER BY e.status='answering' DESC,a.number=?2 DESC,r.place,e.id DESC) AS used
 FROM recent r JOIN aside a ON a.root=?1 AND a.number=r.number JOIN aside_exchange e ON e.root=a.root AND e.number=a.number
 WHERE r.place<=?3 OR a.number=?2)
 WHERE used<=?4 ORDER BY number,id`, root, include, limit, maxListBytes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Aside{}
	for rows.Next() {
		var a Aside
		var e Exchange
		if err := rows.Scan(&a.Number, &a.AskedAt, &a.Dismissed, &a.SharedThrough, &e.ID, &e.Question, &e.Answer, &e.Status, &e.Error, &e.AskedAt, &e.FinishedAt); err != nil {
			return nil, err
		}
		if n := len(out); n == 0 || out[n-1].Number != a.Number {
			out = append(out, a)
		}
		last := &out[len(out)-1]
		last.Exchanges = append(last.Exchanges, e)
	}
	return out, rows.Err()
}

// opening returns a's first answered exchange, and whether a lacks it.
func (s store) opening(ctx context.Context, root string, a Aside) (e Exchange, cut bool, err error) {
	if a.Exchanges[0].ID == 1 {
		return e, false, nil
	}
	err = s.db.ReadOnlySQL().QueryRowContext(ctx, `SELECT id,question,answer,status,asked_at,finished_at FROM aside_exchange
 WHERE root=? AND number=? AND status='answered' ORDER BY id LIMIT 1`, root, a.Number).Scan(&e.ID, &e.Question, &e.Answer, &e.Status, &e.AskedAt, &e.FinishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return e, false, nil
	}
	return e, err == nil && e.ID < a.Exchanges[0].ID, err
}

// begin records an unfinished exchange and its helper before the helper runs.
// number 0 starts a new aside; retry replaces the latest failed exchange.
func (s store) begin(ctx context.Context, root string, number int, question, helper, platform string, retry bool, maxRunning int, now int64) (k key, asked string, err error) {
	k = key{root: root, number: number, helper: helper}
	asked = question
	err = s.write(ctx, func(tx *sql.Tx) error {
		if number == 0 {
			if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(number),0)+1 FROM aside WHERE root=?`, root).Scan(&k.number); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO aside(root,number,asked_at) VALUES(?,?,?)`, root, k.number, now); err != nil {
				return err
			}
			k.id = 1
		} else {
			var status Status
			var previous string
			err := tx.QueryRowContext(ctx, `SELECT id,status,question FROM aside_exchange WHERE root=? AND number=? ORDER BY id DESC LIMIT 1`, root, number).Scan(&k.id, &status, &previous)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				return errUnknown
			case err != nil:
				return err
			case status == Answering:
				return errAnswering
			case retry && status != Failed:
				return refuse(http.StatusConflict, "That side question was already answered.")
			}
			if retry {
				asked = previous
			} else {
				k.id++
			}
			if _, err := tx.ExecContext(ctx, `UPDATE aside SET dismissed=0 WHERE root=? AND number=?`, root, number); err != nil {
				return err
			}
		}
		var running int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM aside_exchange WHERE status='answering' AND root=?`, root).Scan(&running); err != nil {
			return err
		}
		if running >= maxRunning {
			return refuse(http.StatusTooManyRequests, "%d side questions are still being answered. Wait for one, or stop it first.", running)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO aside_exchange(root,number,id,question,status,helper_id,asked_at) VALUES(?,?,?,?,'answering',?,?)
 ON CONFLICT(root,number,id) DO UPDATE SET status='answering',answer='',error='',helper_id=excluded.helper_id,asked_at=excluded.asked_at,finished_at=0`,
			root, k.number, k.id, asked, helper, now); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO aside_helper(id,platform) VALUES(?,?)`, helper, platform)
		return err
	})
	return k, asked, err
}

// finish settles a run once; a stopped or replaced run changes nothing.
func (s store) finish(ctx context.Context, k key, answer, failure string, now int64) (bool, error) {
	status := Answered
	if failure != "" {
		status = Failed
	}
	res, err := s.db.SQL().ExecContext(ctx, `UPDATE aside_exchange SET status=?,answer=?,error=?,finished_at=?
 WHERE root=? AND number=? AND id=? AND helper_id=? AND status='answering'`, status, answer, failure, now, k.root, k.number, k.id, k.helper)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// running returns the unfinished run of one aside.
func (s store) running(ctx context.Context, root string, number int) (key, bool, error) {
	k := key{root: root, number: number}
	err := s.db.SQL().QueryRowContext(ctx, `SELECT id,helper_id FROM aside_exchange WHERE root=? AND number=? AND status='answering'`, root, number).Scan(&k.id, &k.helper)
	if errors.Is(err, sql.ErrNoRows) {
		return k, false, nil
	}
	return k, err == nil, err
}

func (s store) dismiss(ctx context.Context, root string, number int, dismissed bool) error {
	res, err := s.db.SQL().ExecContext(ctx, `UPDATE aside SET dismissed=? WHERE root=? AND number=?`, dismissed, root, number)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	return errUnknown
}

// share records what the main agent was given. It never moves backwards.
func (s store) share(ctx context.Context, root string, shares []Share) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		for _, share := range shares {
			if _, err := tx.ExecContext(ctx, `UPDATE aside SET shared_through=max(shared_through,?) WHERE root=? AND number=?`, share.Through, root, share.Number); err != nil {
				return err
			}
		}
		return nil
	})
}

// interrupt fails every run a previous process left unfinished.
func (s store) interrupt(ctx context.Context, message string, now int64) error {
	_, err := s.db.SQL().ExecContext(ctx, `UPDATE aside_exchange SET status='failed',error=?,finished_at=? WHERE status='answering'`, message, now)
	return err
}

type helper struct{ id, platform string }

func (s store) helpers(ctx context.Context) ([]helper, error) {
	rows, err := s.db.ReadOnlySQL().QueryContext(ctx, `SELECT id,platform FROM aside_helper ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []helper
	for rows.Next() {
		var h helper
		if err := rows.Scan(&h.id, &h.platform); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s store) forgetHelper(ctx context.Context, id string) error {
	_, err := s.db.SQL().ExecContext(ctx, `DELETE FROM aside_helper WHERE id=?`, id)
	return err
}

func (s store) write(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}
