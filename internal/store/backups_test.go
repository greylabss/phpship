package store

import (
	"database/sql"
	"errors"
	"testing"
	"time"
)

func TestBackupRows(t *testing.T) {
	s := openTest(t)
	p, _ := s.CreateProject("acme", "acme", "https://x/acme", "")
	pid := p.ID

	b, err := s.CreateBackup(&pid, BackupMySQL)
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != BackupRunning || b.ProjectID == nil || *b.ProjectID != pid {
		t.Fatalf("row: %+v", b)
	}
	if err := s.FinishBackup(b.ID, BackupSuccess, "k1", 100, "abc", 12, ""); err != nil {
		t.Fatal(err)
	}
	got, _ := s.BackupByID(b.ID)
	if got.Status != BackupSuccess || got.ObjectKey != "k1" || got.SizeBytes != 100 || got.Checksum != "abc" || got.DurationMs != 12 {
		t.Fatalf("finished: %+v", got)
	}

	st, err := s.CreateBackup(nil, BackupState)
	if err != nil {
		t.Fatal(err)
	}
	if st.ProjectID != nil || st.Kind != BackupState {
		t.Fatalf("state row: %+v", st)
	}

	rows, err := s.ProjectBackups(pid, "", 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("project rows: %d %v", len(rows), err)
	}
	rows, _ = s.ProjectBackups(pid, BackupVolume, 10)
	if len(rows) != 0 {
		t.Fatalf("kind filter ignored: %d", len(rows))
	}
	srows, err := s.StateBackups(10)
	if err != nil || len(srows) != 1 || srows[0].ID != st.ID {
		t.Fatalf("state rows: %+v %v", srows, err)
	}

	// Watermark skips running rows.
	if _, err := s.LatestBackup(&pid, BackupMySQL); err != nil {
		t.Fatalf("watermark: %v", err)
	}
	if _, err := s.LatestBackup(&pid, BackupVolume); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("empty watermark: %v", err)
	}
	if _, err := s.LatestBackup(nil, BackupState); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("running-only watermark: %v", err)
	}

	// Stale sweep fails old running rows only.
	old := time.Now().Add(-2 * time.Hour)
	if _, err := s.db.Exec(`UPDATE backups SET created_at = ? WHERE id = ?`,
		old.Format(time.RFC3339Nano), st.ID); err != nil {
		t.Fatal(err)
	}
	n, err := s.FailStaleRunning(time.Now().Add(-time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	st2, _ := s.BackupByID(st.ID)
	if st2.Status != BackupFailed {
		t.Fatalf("stale status: %q", st2.Status)
	}

	if err := s.DeleteBackup(b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BackupByID(b.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("row left: %v", err)
	}
}

func TestSettings(t *testing.T) {
	s := openTest(t)
	if _, err := s.GetSetting("nope"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing: %v", err)
	}
	if err := s.SetSetting("k", "v1"); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.GetSetting("k"); v != "v1" {
		t.Fatalf("v=%q", v)
	}
	if err := s.SetSetting("k", "v2"); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.GetSetting("k"); v != "v2" {
		t.Fatalf("v=%q", v)
	}
}

func TestProjectBackupDefaults(t *testing.T) {
	s := openTest(t)
	p, _ := s.CreateProject("acme", "acme", "https://x/acme", "")
	if !p.BackupEnabled || p.BackupSchedule != "0 2 * * *" || p.BackupKeepDaily != 7 || p.BackupKeepWeekly != 4 {
		t.Fatalf("defaults: %+v", p)
	}
	f, sched, d, w := false, "@hourly", 3, 2
	got, err := s.UpdateProjectSettings(p.ID, ProjectSettings{
		BackupEnabled: &f, BackupSchedule: &sched, BackupKeepDaily: &d, BackupKeepWeekly: &w,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.BackupEnabled || got.BackupSchedule != "@hourly" || got.BackupKeepDaily != 3 || got.BackupKeepWeekly != 2 {
		t.Fatalf("updated: %+v", got)
	}
}
