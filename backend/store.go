package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Схема повторяет shema.sql, адаптирована под SQLite.
// Время хранится строками ровно в том виде, в каком его прислал клиент.
const schema = `
CREATE TABLE IF NOT EXISTS trainings (
    id    INTEGER PRIMARY KEY,
    date  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS exercises (
    id    INTEGER PRIMARY KEY,
    name  TEXT NOT NULL UNIQUE
);

CREATE TABLE IF NOT EXISTS sets (
    id           INTEGER PRIMARY KEY,
    training_id  INTEGER NOT NULL REFERENCES trainings(id),
    exercise_id  INTEGER NOT NULL REFERENCES exercises(id),
    weight_kg    REAL,
    reps         INTEGER NOT NULL,
    started_at   TEXT,
    finished_at  TEXT
);

CREATE TABLE IF NOT EXISTS meta (
    key    TEXT PRIMARY KEY,
    value  TEXT NOT NULL
);
`

type Training struct {
	ID   int64  `json:"id"`
	Date string `json:"date"`
}

type Exercise struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type Set struct {
	ID         int64    `json:"id"`
	TrainingID int64    `json:"training_id"`
	ExerciseID int64    `json:"exercise_id"`
	WeightKg   *float64 `json:"weight_kg"`
	Reps       float64  `json:"reps"`
	StartedAt  *string  `json:"started_at"`
	FinishedAt *string  `json:"finished_at"`
}

type NextID struct {
	Training int64 `json:"training"`
	Exercise int64 `json:"exercise"`
	Set      int64 `json:"set"`
}

// Data — вся "база" пользователя в том же формате, что и localStorage фронтенда.
type Data struct {
	Trainings []Training `json:"trainings"`
	Exercises []Exercise `json:"exercises"`
	Sets      []Set      `json:"sets"`
	NextID    NextID     `json:"nextId"`
}

type Meta struct {
	Revision  int64  `json:"revision"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

type Snapshot struct {
	Meta
	Data
}

var ErrConflict = errors.New("revision conflict")

type ValidationError struct{ msg string }

func (e *ValidationError) Error() string { return e.msg }

func invalid(format string, args ...any) error {
	return &ValidationError{fmt.Sprintf(format, args...)}
}

type Store struct {
	db *sql.DB
	mu sync.Mutex
}

func OpenStore(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Load(ctx context.Context) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback()
	return loadTx(ctx, tx)
}

// Replace атомарно заменяет все данные, если baseRevision совпадает с текущей ревизией.
// При несовпадении возвращает ErrConflict и актуальный снимок с сервера.
func (s *Store) Replace(ctx context.Context, baseRevision int64, d Data) (Snapshot, error) {
	if err := validate(&d); err != nil {
		return Snapshot{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback()

	meta, err := loadMeta(ctx, tx)
	if err != nil {
		return Snapshot{}, err
	}
	if meta.Revision != baseRevision {
		snap, err := loadTx(ctx, tx)
		if err != nil {
			return Snapshot{}, err
		}
		return snap, ErrConflict
	}

	for _, q := range []string{"DELETE FROM sets", "DELETE FROM trainings", "DELETE FROM exercises"} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return Snapshot{}, err
		}
	}
	for _, t := range d.Trainings {
		if _, err := tx.ExecContext(ctx, "INSERT INTO trainings (id, date) VALUES (?, ?)", t.ID, t.Date); err != nil {
			return Snapshot{}, err
		}
	}
	for _, e := range d.Exercises {
		if _, err := tx.ExecContext(ctx, "INSERT INTO exercises (id, name) VALUES (?, ?)", e.ID, e.Name); err != nil {
			return Snapshot{}, err
		}
	}
	for _, st := range d.Sets {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO sets (id, training_id, exercise_id, weight_kg, reps, started_at, finished_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
			st.ID, st.TrainingID, st.ExerciseID, st.WeightKg, st.Reps, st.StartedAt, st.FinishedAt); err != nil {
			return Snapshot{}, err
		}
	}

	newMeta := Meta{Revision: meta.Revision + 1, UpdatedAt: time.Now().UTC().Format(time.RFC3339)}
	values := map[string]string{
		"revision":         strconv.FormatInt(newMeta.Revision, 10),
		"updated_at":       newMeta.UpdatedAt,
		"next_id_training": strconv.FormatInt(d.NextID.Training, 10),
		"next_id_exercise": strconv.FormatInt(d.NextID.Exercise, 10),
		"next_id_set":      strconv.FormatInt(d.NextID.Set, 10),
	}
	for k, v := range values {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", k, v); err != nil {
			return Snapshot{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Meta: newMeta, Data: d}, nil
}

func validate(d *Data) error {
	if d.Trainings == nil {
		d.Trainings = []Training{}
	}
	if d.Exercises == nil {
		d.Exercises = []Exercise{}
	}
	if d.Sets == nil {
		d.Sets = []Set{}
	}

	var maxT, maxE, maxS int64
	trainings := make(map[int64]bool, len(d.Trainings))
	for _, t := range d.Trainings {
		if trainings[t.ID] {
			return invalid("duplicate training id %d", t.ID)
		}
		if t.Date == "" {
			return invalid("training %d has empty date", t.ID)
		}
		trainings[t.ID] = true
		maxT = max(maxT, t.ID)
	}
	exercises := make(map[int64]bool, len(d.Exercises))
	names := make(map[string]bool, len(d.Exercises))
	for _, e := range d.Exercises {
		if exercises[e.ID] {
			return invalid("duplicate exercise id %d", e.ID)
		}
		if names[e.Name] {
			return invalid("duplicate exercise name %q", e.Name)
		}
		exercises[e.ID] = true
		names[e.Name] = true
		maxE = max(maxE, e.ID)
	}
	sets := make(map[int64]bool, len(d.Sets))
	for _, st := range d.Sets {
		if sets[st.ID] {
			return invalid("duplicate set id %d", st.ID)
		}
		if !trainings[st.TrainingID] {
			return invalid("set %d references unknown training %d", st.ID, st.TrainingID)
		}
		if !exercises[st.ExerciseID] {
			return invalid("set %d references unknown exercise %d", st.ID, st.ExerciseID)
		}
		sets[st.ID] = true
		maxS = max(maxS, st.ID)
	}

	d.NextID.Training = max(d.NextID.Training, maxT+1)
	d.NextID.Exercise = max(d.NextID.Exercise, maxE+1)
	d.NextID.Set = max(d.NextID.Set, maxS+1)
	return nil
}

func readMeta(ctx context.Context, tx *sql.Tx) (map[string]string, error) {
	rows, err := tx.QueryContext(ctx, "SELECT key, value FROM meta")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		m[k] = v
	}
	return m, rows.Err()
}

func metaInt(m map[string]string, key string) int64 {
	n, _ := strconv.ParseInt(m[key], 10, 64)
	return n
}

func loadMeta(ctx context.Context, tx *sql.Tx) (Meta, error) {
	m, err := readMeta(ctx, tx)
	if err != nil {
		return Meta{}, err
	}
	return Meta{Revision: metaInt(m, "revision"), UpdatedAt: m["updated_at"]}, nil
}

func loadTx(ctx context.Context, tx *sql.Tx) (Snapshot, error) {
	m, err := readMeta(ctx, tx)
	if err != nil {
		return Snapshot{}, err
	}
	snap := Snapshot{
		Meta: Meta{Revision: metaInt(m, "revision"), UpdatedAt: m["updated_at"]},
		Data: Data{
			Trainings: []Training{},
			Exercises: []Exercise{},
			Sets:      []Set{},
			NextID: NextID{
				Training: metaInt(m, "next_id_training"),
				Exercise: metaInt(m, "next_id_exercise"),
				Set:      metaInt(m, "next_id_set"),
			},
		},
	}

	rows, err := tx.QueryContext(ctx, "SELECT id, date FROM trainings ORDER BY id")
	if err != nil {
		return Snapshot{}, err
	}
	for rows.Next() {
		var t Training
		if err := rows.Scan(&t.ID, &t.Date); err != nil {
			rows.Close()
			return Snapshot{}, err
		}
		snap.Trainings = append(snap.Trainings, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Snapshot{}, err
	}

	rows, err = tx.QueryContext(ctx, "SELECT id, name FROM exercises ORDER BY id")
	if err != nil {
		return Snapshot{}, err
	}
	for rows.Next() {
		var e Exercise
		if err := rows.Scan(&e.ID, &e.Name); err != nil {
			rows.Close()
			return Snapshot{}, err
		}
		snap.Exercises = append(snap.Exercises, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Snapshot{}, err
	}

	rows, err = tx.QueryContext(ctx,
		"SELECT id, training_id, exercise_id, weight_kg, reps, started_at, finished_at FROM sets ORDER BY id")
	if err != nil {
		return Snapshot{}, err
	}
	for rows.Next() {
		var st Set
		if err := rows.Scan(&st.ID, &st.TrainingID, &st.ExerciseID, &st.WeightKg, &st.Reps, &st.StartedAt, &st.FinishedAt); err != nil {
			rows.Close()
			return Snapshot{}, err
		}
		snap.Sets = append(snap.Sets, st)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Snapshot{}, err
	}

	if err := validate(&snap.Data); err != nil {
		return Snapshot{}, err
	}
	return snap, nil
}
