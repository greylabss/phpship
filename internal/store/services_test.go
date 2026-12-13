package store

import (
	"database/sql"
	"errors"
	"testing"
)

func TestServices(t *testing.T) {
	s := openTest(t)
	p, _ := s.CreateProject("acme", "acme", "https://x/acme", "")
	svc, err := s.CreateService(p.ID, "mysql", "p1_acme", "u1_acme", "ct", "phpship-mysql")
	if err != nil {
		t.Fatal(err)
	}
	if svc.Engine != "mysql" || svc.DBPassword != "ct" {
		t.Fatalf("service: %+v", svc)
	}
	if _, err := s.CreateService(p.ID, "mysql", "x", "y", "ct", "h"); err == nil {
		t.Fatal("duplicate service accepted")
	}
	got, err := s.Service(p.ID, "mysql")
	if err != nil || got.DBName != "p1_acme" {
		t.Fatalf("get: %+v %v", got, err)
	}
	if _, err := s.Service(p.ID, "redis"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing: %v", err)
	}
	all, _ := s.Services(p.ID)
	if len(all) != 1 {
		t.Fatalf("list: %v", all)
	}
	proj, _ := s.ProjectByID(p.ID)
	if !proj.NeedsRedeploy {
		t.Fatal("provision did not flag the project")
	}
	if err := s.SetServicePassword(p.ID, "mysql", "ct2"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Service(p.ID, "mysql")
	if got.DBPassword != "ct2" {
		t.Fatal("password not rotated")
	}
	if err := s.SetServicePassword(p.ID, "redis", "x"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("rotate missing: %v", err)
	}
	if err := s.DeleteService(p.ID, "mysql"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteService(p.ID, "mysql"); err != nil {
		t.Fatalf("second delete: %v", err)
	}
	// Project delete drops service rows too.
	if _, err := s.CreateService(p.ID, "mysql", "d", "u", "ct", "h"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.Services(p.ID); len(all) != 0 {
		t.Fatalf("services left: %v", all)
	}
}
