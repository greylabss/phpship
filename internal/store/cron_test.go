package store

import (
	"database/sql"
	"errors"
	"testing"
)

func TestJobs(t *testing.T) {
	s := openTest(t)
	p, _ := s.CreateProject("acme", "acme", "https://x/acme", "")
	j, err := s.CreateJob(p.ID, "nightly", "0 2 * * *", "php artisan backup", 300, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateJob(p.ID, "nightly", "* * * * *", "x", 60, true); err == nil {
		t.Fatal("duplicate job name accepted")
	}
	// Same name on another project is fine.
	p2, _ := s.CreateProject("shop", "shop", "https://x/shop", "")
	if _, err := s.CreateJob(p2.ID, "nightly", "* * * * *", "x", 60, true); err != nil {
		t.Fatal(err)
	}
	all, _ := s.Jobs(p.ID)
	if len(all) != 1 || all[0].Name != "nightly" {
		t.Fatalf("jobs: %+v", all)
	}
	got, err := s.JobByName(p.ID, "nightly")
	if err != nil || got.ID != j.ID {
		t.Fatalf("by name: %+v %v", got, err)
	}
	if _, err := s.JobByName(p.ID, "ghost"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("ghost: %v", err)
	}
	if err := s.UpdateJob(j.ID, "nightly", "0 3 * * *", "php artisan backup", 600, false); err != nil {
		t.Fatal(err)
	}
	got, _ = s.JobByID(j.ID)
	if got.Schedule != "0 3 * * *" || got.TimeoutSecs != 600 || got.Enabled {
		t.Fatalf("updated: %+v", got)
	}
	if enabled, _ := s.EnabledJobs(); len(enabled) != 1 { // only shop's
		t.Fatalf("enabled: %d", len(enabled))
	}
	if err := s.DeleteJob(j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.JobByID(j.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("job left behind")
	}
}

func TestRuns(t *testing.T) {
	s := openTest(t)
	p, _ := s.CreateProject("acme", "acme", "https://x/acme", "")
	j, _ := s.CreateJob(p.ID, "j", "* * * * *", "echo hi", 60, true)

	id1, claimed, err := s.ClaimRun(j.ID, 50)
	if err != nil || !claimed {
		t.Fatalf("claim: %v %v", id1, err)
	}
	if _, claimed, _ := s.ClaimRun(j.ID, 50); claimed {
		t.Fatal("overlapping claim succeeded")
	}
	if err := s.FinishRun(id1, RunSuccess, 0, 120, "hi\n"); err != nil {
		t.Fatal(err)
	}
	id2, claimed, _ := s.ClaimRun(j.ID, 50)
	if !claimed || id2 == id1 {
		t.Fatal("second claim failed")
	}
	_ = s.FinishRun(id2, RunFailed, 3, 5, "boom")
	runs, _ := s.Runs(j.ID, 10)
	if len(runs) != 2 || runs[0].ID != id2 || runs[0].Status != RunFailed || runs[0].ExitCode != 3 {
		t.Fatalf("runs: %+v", runs)
	}
	if runs[1].Output != "hi\n" || runs[1].DurationMs != 120 {
		t.Fatalf("run detail: %+v", runs[1])
	}
	if _, ok := s.LastRunStarted(j.ID); !ok {
		t.Fatal("no last run")
	}
	// Pruning keeps the newest N.
	for i := 0; i < 5; i++ {
		id, claimed, err := s.ClaimRun(j.ID, 3)
		if err != nil || !claimed {
			t.Fatal(err)
		}
		_ = s.FinishRun(id, RunSuccess, 0, 0, "")
	}
	runs, _ = s.Runs(j.ID, 100)
	if len(runs) != 3 {
		t.Fatalf("%d runs left, want 3", len(runs))
	}
}

func TestWorker(t *testing.T) {
	s := openTest(t)
	p, _ := s.CreateProject("acme", "acme", "https://x/acme", "")
	if w, _ := s.GetWorker(p.ID); w != nil {
		t.Fatal("worker exists before set")
	}
	if err := s.SetWorker(p.ID, "php artisan queue:work", true); err != nil {
		t.Fatal(err)
	}
	w, _ := s.GetWorker(p.ID)
	if w.Command != "php artisan queue:work" || !w.Enabled {
		t.Fatalf("worker: %+v", w)
	}
	if err := s.SetWorkerContainer(p.ID, "c1"); err != nil {
		t.Fatal(err)
	}
	w, _ = s.GetWorker(p.ID)
	if w.Container != "c1" {
		t.Fatalf("container: %+v", w)
	}
	// Disabling clears the container slot.
	if err := s.SetWorker(p.ID, "php artisan queue:work", false); err != nil {
		t.Fatal(err)
	}
	w, _ = s.GetWorker(p.ID)
	if w.Enabled || w.Container != "" {
		t.Fatalf("disabled: %+v", w)
	}
	// Project delete drops jobs, runs and workers.
	j, _ := s.CreateJob(p.ID, "j", "* * * * *", "x", 60, true)
	_, _, _ = s.ClaimRun(j.ID, 50)
	if err := s.DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.Jobs(p.ID); len(all) != 0 {
		t.Fatal("jobs left behind")
	}
	if runs, _ := s.Runs(j.ID, 10); len(runs) != 0 {
		t.Fatal("runs left behind")
	}
	if w, _ := s.GetWorker(p.ID); w != nil {
		t.Fatal("worker left behind")
	}
}
