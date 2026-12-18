// Package store keeps accounts, keys, jobs and usage in CockroachDB,
// and documents, results and schemas in MongoDB.
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound = errors.New("not found")
	ErrQuota    = errors.New("monthly page quota exceeded")
)

type SQL struct{ db *pgxpool.Pool }

const ddl = `
CREATE TABLE IF NOT EXISTS accounts (
  id UUID PRIMARY KEY, name STRING NOT NULL, monthly_page_limit INT NOT NULL DEFAULT 0,
  disabled BOOL NOT NULL DEFAULT false, created_at TIMESTAMPTZ NOT NULL DEFAULT now());
CREATE TABLE IF NOT EXISTS api_keys (
  id UUID PRIMARY KEY, account_id UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  name STRING NOT NULL, prefix STRING NOT NULL, hash STRING NOT NULL UNIQUE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(), last_used_at TIMESTAMPTZ, revoked_at TIMESTAMPTZ);
CREATE TABLE IF NOT EXISTS jobs (
  id UUID PRIMARY KEY, account_id UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  kind STRING NOT NULL, status STRING NOT NULL DEFAULT 'queued', filename STRING NOT NULL DEFAULT '',
  pages INT NOT NULL DEFAULT 0, pages_done INT NOT NULL DEFAULT 0, error STRING NOT NULL DEFAULT '',
  attempts INT NOT NULL DEFAULT 0, lease_until TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(), finished_at TIMESTAMPTZ,
  INDEX jobs_queue (status, created_at), INDEX jobs_account (account_id, created_at DESC));
CREATE TABLE IF NOT EXISTS usage_events (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(), account_id UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  job_id UUID NOT NULL, kind STRING NOT NULL, pages INT NOT NULL, tokens INT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(), INDEX usage_account (account_id, created_at));
`

func OpenSQL(ctx context.Context, url string) (*SQL, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	dbName := cfg.ConnConfig.Database
	boot := cfg.ConnConfig.Copy()
	boot.Database = "defaultdb"
	conn, err := pgx.ConnectConfig(ctx, boot)
	if err != nil {
		return nil, err
	}
	_, err = conn.Exec(ctx, "CREATE DATABASE IF NOT EXISTS "+pgx.Identifier{dbName}.Sanitize())
	conn.Close(ctx)
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	for _, stmt := range strings.Split(ddl, ";") {
		if strings.TrimSpace(stmt) == "" {
			continue
		}
		if _, err := pool.Exec(ctx, stmt); err != nil {
			return nil, err
		}
	}
	return &SQL{pool}, nil
}

func (s *SQL) Ping(ctx context.Context) error { return s.db.Ping(ctx) }
func (s *SQL) Close()                         { s.db.Close() }

type Account struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	PageLimit int       `json:"monthly_page_limit"` // 0 = unlimited
	Disabled  bool      `json:"disabled"`
	CreatedAt time.Time `json:"created_at"`
	PagesUsed int       `json:"pages_this_month"`
}

const monthPages = `COALESCE((SELECT sum(pages) FROM usage_events u WHERE u.account_id=a.id AND u.created_at >= date_trunc('month', now())),0)::INT`
const accountCols = `a.id::STRING, a.name, a.monthly_page_limit, a.disabled, a.created_at, ` + monthPages

func scanAccount(r pgx.Row) (a Account, err error) {
	err = r.Scan(&a.ID, &a.Name, &a.PageLimit, &a.Disabled, &a.CreatedAt, &a.PagesUsed)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

func (s *SQL) CreateAccount(ctx context.Context, name string, limit int) (Account, error) {
	id := uuid.NewString()
	if _, err := s.db.Exec(ctx, `INSERT INTO accounts (id,name,monthly_page_limit) VALUES ($1,$2,$3)`, id, name, limit); err != nil {
		return Account{}, err
	}
	return s.Account(ctx, id)
}

func (s *SQL) Account(ctx context.Context, id string) (Account, error) {
	return scanAccount(s.db.QueryRow(ctx, `SELECT `+accountCols+` FROM accounts a WHERE a.id=$1`, id))
}

func (s *SQL) Accounts(ctx context.Context) ([]Account, error) {
	rows, err := s.db.Query(ctx, `SELECT `+accountCols+` FROM accounts a ORDER BY a.created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Account{}
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *SQL) UpdateAccount(ctx context.Context, id string, limit *int, disabled *bool) error {
	t, err := s.db.Exec(ctx, `UPDATE accounts SET monthly_page_limit=COALESCE($2,monthly_page_limit), disabled=COALESCE($3,disabled) WHERE id=$1`, id, limit, disabled)
	if err == nil && t.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

type Key struct {
	ID         string     `json:"id"`
	AccountID  string     `json:"account_id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
}

func hashKey(k string) string {
	h := sha256.Sum256([]byte(k))
	return hex.EncodeToString(h[:])
}

// CreateKey returns the secret once; only its hash is stored.
func (s *SQL) CreateKey(ctx context.Context, accountID, name string) (secret string, k Key, err error) {
	b := make([]byte, 24)
	if _, err = rand.Read(b); err != nil {
		return
	}
	secret = "sd_" + hex.EncodeToString(b)
	k = Key{ID: uuid.NewString(), AccountID: accountID, Name: name, Prefix: secret[:11], CreatedAt: time.Now()}
	_, err = s.db.Exec(ctx, `INSERT INTO api_keys (id,account_id,name,prefix,hash) VALUES ($1,$2,$3,$4,$5)`,
		k.ID, accountID, name, k.Prefix, hashKey(secret))
	return
}

func (s *SQL) Keys(ctx context.Context, accountID string) ([]Key, error) {
	rows, err := s.db.Query(ctx, `SELECT id::STRING,account_id::STRING,name,prefix,created_at,last_used_at,revoked_at FROM api_keys WHERE account_id=$1 ORDER BY created_at DESC`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Key{}
	for rows.Next() {
		var k Key
		if err := rows.Scan(&k.ID, &k.AccountID, &k.Name, &k.Prefix, &k.CreatedAt, &k.LastUsedAt, &k.RevokedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *SQL) RevokeKey(ctx context.Context, accountID, keyID string) error {
	t, err := s.db.Exec(ctx, `UPDATE api_keys SET revoked_at=now() WHERE id=$1 AND account_id=$2 AND revoked_at IS NULL`, keyID, accountID)
	if err == nil && t.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// Authenticate resolves a secret key to its account.
func (s *SQL) Authenticate(ctx context.Context, secret string) (accountID, keyID string, err error) {
	err = s.db.QueryRow(ctx, `UPDATE api_keys SET last_used_at=now() WHERE hash=$1 AND revoked_at IS NULL
		AND EXISTS (SELECT 1 FROM accounts a WHERE a.id=api_keys.account_id AND NOT a.disabled)
		RETURNING account_id::STRING, id::STRING`, hashKey(secret)).Scan(&accountID, &keyID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

type Job struct {
	ID         string     `json:"request_id"`
	AccountID  string     `json:"-"`
	Kind       string     `json:"kind"`
	Status     string     `json:"status"` // queued, processing, complete, failed
	Filename   string     `json:"filename"`
	Pages      int        `json:"page_count"`
	PagesDone  int        `json:"pages_done"`
	Error      string     `json:"error,omitempty"`
	Attempts   int        `json:"-"`
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

const jobCols = `id::STRING,account_id::STRING,kind,status,filename,pages,pages_done,error,attempts,created_at,finished_at`

func scanJob(r pgx.Row) (j Job, err error) {
	err = r.Scan(&j.ID, &j.AccountID, &j.Kind, &j.Status, &j.Filename, &j.Pages, &j.PagesDone, &j.Error, &j.Attempts, &j.CreatedAt, &j.FinishedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

// Enqueue inserts a job only if the account's monthly quota allows its pages,
// counting pages already reserved by unfinished jobs.
func (s *SQL) Enqueue(ctx context.Context, j Job) error {
	for attempt := 0; ; attempt++ {
		err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
			var limit, used, reserved int
			// FOR UPDATE serialises concurrent submissions of one account.
			if err := tx.QueryRow(ctx, `SELECT monthly_page_limit FROM accounts WHERE id=$1 FOR UPDATE`, j.AccountID).Scan(&limit); err != nil {
				return err
			}
			if limit > 0 {
				if err := tx.QueryRow(ctx, `SELECT `+monthPages+` FROM accounts a WHERE a.id=$1`, j.AccountID).Scan(&used); err != nil {
					return err
				}
				if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(pages),0)::INT FROM jobs WHERE account_id=$1 AND status IN ('queued','processing')`, j.AccountID).Scan(&reserved); err != nil {
					return err
				}
				if used+reserved+j.Pages > limit {
					return ErrQuota
				}
			}
			_, err := tx.Exec(ctx, `INSERT INTO jobs (id,account_id,kind,filename,pages) VALUES ($1,$2,$3,$4,$5)`,
				j.ID, j.AccountID, j.Kind, j.Filename, j.Pages)
			return err
		})
		if err != nil && attempt < 5 && strings.Contains(err.Error(), "40001") {
			continue // serialization retry
		}
		return err
	}
}

// Claim takes the oldest runnable job, including ones whose worker died.
func (s *SQL) Claim(ctx context.Context, lease time.Duration) (Job, error) {
	return scanJob(s.db.QueryRow(ctx, `UPDATE jobs SET status='processing', attempts=attempts+1, pages_done=0,
		lease_until=now()+$1::INTERVAL
		WHERE id = (SELECT id FROM jobs WHERE status='queued' OR (status='processing' AND lease_until < now())
		            ORDER BY created_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING `+jobCols, lease.String()))
}

func (s *SQL) Progress(ctx context.Context, id string, done int, lease time.Duration) error {
	_, err := s.db.Exec(ctx, `UPDATE jobs SET pages_done=GREATEST(pages_done,$2), lease_until=now()+$3::INTERVAL WHERE id=$1`, id, done, lease.String())
	return err
}

// Requeue runs a finished job again, to retry pages that failed.
func (s *SQL) Requeue(ctx context.Context, accountID, id string) error {
	t, err := s.db.Exec(ctx, `UPDATE jobs SET status='queued', pages_done=0, attempts=0, error='', finished_at=NULL, lease_until=NULL
		WHERE id=$1 AND account_id=$2 AND status='complete'`, id, accountID)
	if err == nil && t.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// Release puts a running job back in the queue without counting the attempt.
func (s *SQL) Release(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `UPDATE jobs SET status='queued', lease_until=NULL, attempts=GREATEST(attempts-1,0) WHERE id=$1 AND status='processing'`, id)
	return err
}

// Complete marks the job done. Only pages that were read are billed.
func (s *SQL) Complete(ctx context.Context, j Job, billed, tokens int) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		t, err := tx.Exec(ctx, `UPDATE jobs SET status='complete', pages_done=pages, finished_at=now(), lease_until=NULL WHERE id=$1 AND status='processing'`, j.ID)
		if err != nil || t.RowsAffected() == 0 || billed == 0 {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO usage_events (account_id,job_id,kind,pages,tokens) VALUES ($1,$2,$3,$4,$5)`, j.AccountID, j.ID, j.Kind, billed, tokens)
		return err
	})
}

func (s *SQL) Fail(ctx context.Context, id, msg string) error {
	_, err := s.db.Exec(ctx, `UPDATE jobs SET status='failed', error=$2, finished_at=now(), lease_until=NULL WHERE id=$1`, id, msg)
	return err
}

func (s *SQL) Job(ctx context.Context, accountID, id string) (Job, error) {
	if _, err := uuid.Parse(id); err != nil {
		return Job{}, ErrNotFound
	}
	return scanJob(s.db.QueryRow(ctx, `SELECT `+jobCols+` FROM jobs WHERE id=$1 AND account_id=$2`, id, accountID))
}

func (s *SQL) Jobs(ctx context.Context, accountID string, limit int) ([]Job, error) {
	rows, err := s.db.Query(ctx, `SELECT `+jobCols+` FROM jobs WHERE account_id=$1 ORDER BY created_at DESC LIMIT $2`, accountID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

type DayUsage struct {
	Day   string `json:"day"`
	Kind  string `json:"kind"`
	Pages int    `json:"pages"`
	Jobs  int    `json:"requests"`
}

func (s *SQL) Usage(ctx context.Context, accountID string) ([]DayUsage, error) {
	rows, err := s.db.Query(ctx, `SELECT to_char(created_at,'YYYY-MM-DD'), kind, sum(pages)::INT, count(*)::INT FROM usage_events
		WHERE account_id=$1 AND created_at > now() - INTERVAL '30 days' GROUP BY 1,2 ORDER BY 1 DESC`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DayUsage{}
	for rows.Next() {
		var d DayUsage
		if err := rows.Scan(&d.Day, &d.Kind, &d.Pages, &d.Jobs); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
