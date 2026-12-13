package store

import (
	"database/sql"
	"errors"
	"testing"
)

func TestEnvVars(t *testing.T) {
	s := openTest(t)
	p, _ := s.CreateProject("acme", "acme", "https://x/acme", "")
	if err := s.SetEnvVar(p.ID, "FOO", "ct1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetEnvVar(p.ID, "9BAD", "ct"); err == nil {
		t.Fatal("bad name accepted")
	}
	if err := s.SetEnvVar(p.ID, "FOO", "ct2"); err != nil {
		t.Fatal(err)
	}
	names, err := s.EnvNames(p.ID)
	if err != nil || len(names) != 1 || names[0].Name != "FOO" {
		t.Fatalf("names=%v err=%v", names, err)
	}
	raw, _ := s.ProjectEnvRaw(p.ID)
	if raw["FOO"] != "ct2" {
		t.Fatalf("raw=%v", raw)
	}
	got, _ := s.ProjectByID(p.ID)
	if !got.NeedsRedeploy {
		t.Fatal("env change did not flag the project")
	}
	if err := s.DeleteEnvVar(p.ID, "FOO"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteEnvVar(p.ID, "FOO"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestGroupsAndAttachments(t *testing.T) {
	s := openTest(t)
	g1, err := s.CreateGroup("stripe", "payments")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateGroup("stripe", "dup"); err == nil {
		t.Fatal("duplicate group accepted")
	}
	if _, err := s.CreateGroup("bad name!", ""); err == nil {
		t.Fatal("bad group name accepted")
	}
	p1, _ := s.CreateProject("a", "a", "https://x/a", "")
	p2, _ := s.CreateProject("b", "b", "https://x/b", "")
	if err := s.SetGroupVar(g1.ID, "KEY", "ct"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetGroupVar(g1.ID, "9BAD", "ct"); err == nil {
		t.Fatal("bad var name accepted")
	}
	isNew, err := s.AttachGroup(g1.ID, p1.ID)
	if err != nil || !isNew {
		t.Fatalf("attach: %v %v", isNew, err)
	}
	isNew, err = s.AttachGroup(g1.ID, p1.ID)
	if err != nil || isNew {
		t.Fatalf("re-attach: %v %v", isNew, err)
	}
	if _, err := s.AttachGroup(g1.ID, p2.ID); err != nil {
		t.Fatal(err)
	}
	// A group change flags every attached project.
	got, _ := s.ProjectByID(p1.ID)
	if !got.NeedsRedeploy {
		t.Fatal("attach did not flag the project")
	}
	d, _ := s.CreateDeployment(p1.ID, "a", "main", StatusDeploying)
	if err := s.MarkProduction(p1.ID, d.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = s.ProjectByID(p1.ID)
	if got.NeedsRedeploy {
		t.Fatal("successful deploy did not clear the flag")
	}
	if err := s.SetGroupVar(g1.ID, "KEY", "ct2"); err != nil {
		t.Fatal(err)
	}
	for _, pid := range []int64{p1.ID, p2.ID} {
		got, _ := s.ProjectByID(pid)
		if !got.NeedsRedeploy {
			t.Fatalf("project %d not flagged", pid)
		}
	}
	// Attach order is preserved for precedence.
	g2, _ := s.CreateGroup("mail", "")
	if _, err := s.AttachGroup(g2.ID, p1.ID); err != nil {
		t.Fatal(err)
	}
	groups, _ := s.ProjectGroups(p1.ID)
	if len(groups) != 2 || groups[0].Name != "stripe" || groups[1].Name != "mail" {
		t.Fatalf("attach order: %+v", groups)
	}
	if err := s.DetachGroup(g1.ID, p1.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DetachGroup(g1.ID, p1.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("second detach: %v", err)
	}
	// Deleting the group flags its remaining project and drops everything.
	if err := s.DeleteGroup(g1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GroupByID(g1.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("group still present")
	}
	if vars, _ := s.GroupVarNames(g1.ID); len(vars) != 0 {
		t.Fatal("group vars left behind")
	}
	// Deleting a project drops its env and attachments too.
	if err := s.SetEnvVar(p2.ID, "X", "ct"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProject(p2.ID); err != nil {
		t.Fatal(err)
	}
	if names, _ := s.EnvNames(p2.ID); len(names) != 0 {
		t.Fatal("env left behind")
	}
	if projs, _ := s.GroupProjects(g2.ID); len(projs) != 1 {
		t.Fatalf("attachments left: %v", projs)
	}
}

func TestAudit(t *testing.T) {
	s := openTest(t)
	if err := s.Audit(7, "a@x.io", "group.create", "stripe"); err != nil {
		t.Fatal(err)
	}
	if err := s.Audit(7, "a@x.io", "group.attach", "stripe -> 1"); err != nil {
		t.Fatal(err)
	}
	entries, err := s.AuditList(10)
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries=%v err=%v", entries, err)
	}
	if entries[0].Action != "group.attach" || entries[0].Email != "a@x.io" {
		t.Fatalf("newest first: %+v", entries[0])
	}
}
