package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"phpship/internal/runtime"
	"phpship/internal/store"
)

func (s *Server) registerDeployRoutes(m *http.ServeMux) {
	m.HandleFunc("POST /api/projects/{id}/deploy", s.withUser(s.handleDeploy))
	m.HandleFunc("GET /api/projects/{id}/deployments/{depId}", s.withUser(s.handleDeployment))
	m.HandleFunc("GET /api/projects/{id}/deployments/{depId}/logs", s.withUser(s.handleDeploymentLogs))
	m.HandleFunc("POST /api/projects/{id}/rollback", s.withUser(s.handleRollback))
	m.HandleFunc("POST /api/projects/{id}/deployments/{depId}/stop", s.withUser(s.handleStopDeployment))
}

type deployBody struct {
	Branch string `json:"branch"`
	SHA    string `json:"sha"`
}

// handleDeploy queues a deployment and runs it in the background.
// It answers 202 with the deployment id; clients poll the deployment.
func (s *Server) handleDeploy(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	var b deployBody
	if r.ContentLength != 0 && !decodeBody(w, r, &b) {
		return
	}
	branch := strings.TrimSpace(b.Branch)
	if branch == "" {
		branch = p.Branch
	}
	dep, err := s.startDeploy(p.ID, branch, strings.TrimSpace(b.SHA))
	if errors.Is(err, errNoDeployer) || errors.Is(err, errNoSecrets) {
		writeErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"id": dep.ID, "status": store.StatusQueued})
}

var errNoDeployer = errors.New("deploys are not enabled on this server")

// startDeploy resolves the project's environment, creates a queued deployment
// row, and runs it in the background through the deployer's single-flight
// slot. Shared by manual deploys, the GitHub webhook, and group redeploys.
func (s *Server) startDeploy(projectID int64, branch, sha string) (*store.Deployment, error) {
	if s.deployer == nil {
		return nil, errNoDeployer
	}
	env, err := s.ResolveEnv(projectID)
	if err != nil {
		return nil, err
	}
	dep, err := s.store.CreateDeployment(projectID, sha, branch, store.StatusQueued)
	if err != nil {
		return nil, err
	}
	go func() {
		_, derr := s.deployer.Deploy(context.Background(), projectID, runtime.Options{
			Branch: branch, SHA: sha, DeploymentID: dep.ID, Env: env,
		})
		if errors.As(derr, &runtime.ErrConflict{}) {
			// A deploy was already running; this queued row never started.
			_ = s.store.SetDeploymentStatus(dep.ID, store.StatusSuperseded, derr.Error(), 0)
		}
	}()
	return dep, nil
}

func (s *Server) deploymentFor(w http.ResponseWriter, r *http.Request) *store.Deployment {
	p := s.projectFor(w, r)
	if p == nil {
		return nil
	}
	id, err := strconv.ParseInt(r.PathValue("depId"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad deployment id")
		return nil
	}
	dep, err := s.store.DeploymentByID(id)
	if err != nil || dep.ProjectID != p.ID {
		writeErr(w, http.StatusNotFound, "deployment not found")
		return nil
	}
	return dep
}

func (s *Server) handleDeployment(w http.ResponseWriter, r *http.Request) {
	if dep := s.deploymentFor(w, r); dep != nil {
		writeJSON(w, http.StatusOK, dep)
	}
}

func (s *Server) handleDeploymentLogs(w http.ResponseWriter, r *http.Request) {
	dep := s.deploymentFor(w, r)
	if dep == nil {
		return
	}
	if s.deployer == nil {
		writeErr(w, http.StatusServiceUnavailable, "deploys are not enabled on this server")
		return
	}
	tail := 200
	if v := r.URL.Query().Get("tail"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeErr(w, http.StatusBadRequest, "bad tail value")
			return
		}
		tail = min(n, 5000)
	}
	var (
		out string
		err error
	)
	switch r.URL.Query().Get("type") {
	case "", "build":
		out, err = readBuildLog(s.deployer.LogDir, dep.ID, tail)
	case "runtime":
		if dep.Container == "" {
			writeErr(w, http.StatusNotFound, "deployment has no container")
			return
		}
		out, err = s.deployer.Docker.Logs(r.Context(), dep.Container, tail)
	default:
		writeErr(w, http.StatusBadRequest, "type must be build or runtime")
		return
	}
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(out))
}

// writeEnvTemp writes env vars to a temp --env-file and returns its path
// plus a cleanup func. Empty env yields an empty path and a no-op cleanup.
func writeEnvTemp(env map[string]string) (string, func(), error) {
	if len(env) == 0 {
		return "", func() {}, nil
	}
	f, err := os.CreateTemp("", "phpship-env-*")
	if err != nil {
		return "", nil, err
	}
	path := f.Name()
	cleanup := func() { os.Remove(path) }
	if _, err := f.WriteString(runtime.EnvFileContent(env)); err != nil {
		f.Close()
		cleanup()
		return "", nil, err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return "", nil, err
	}
	return path, cleanup, nil
}

func readBuildLog(logDir string, id int64, tail int) (string, error) {
	data, err := os.ReadFile(filepath.Join(logDir, "deploy-"+strconv.FormatInt(id, 10)+".log"))
	if err != nil {
		return "", errors.New("no build log for this deployment")
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) > tail {
		lines = lines[len(lines)-tail:]
	}
	return strings.Join(lines, "\n"), nil
}

type rollbackBody struct {
	DeploymentID int64 `json:"deployment_id"`
}

func (s *Server) handleRollback(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	if s.deployer == nil {
		writeErr(w, http.StatusServiceUnavailable, "deploys are not enabled on this server")
		return
	}
	var b rollbackBody
	if !decodeBody(w, r, &b) {
		return
	}
	if b.DeploymentID == 0 {
		writeErr(w, http.StatusBadRequest, "deployment_id is required")
		return
	}
	env, err := s.ResolveEnv(p.ID)
	if err != nil {
		if errors.Is(err, errNoSecrets) {
			writeErr(w, http.StatusServiceUnavailable, err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	dep, err := s.deployer.Rollback(r.Context(), p.ID, b.DeploymentID, env)
	if err != nil {
		var conflict runtime.ErrConflict
		if errors.As(err, &conflict) {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, dep)
}

func (s *Server) handleStopDeployment(w http.ResponseWriter, r *http.Request) {
	dep := s.deploymentFor(w, r)
	if dep == nil {
		return
	}
	if s.deployer == nil {
		writeErr(w, http.StatusServiceUnavailable, "deploys are not enabled on this server")
		return
	}
	if err := s.deployer.Stop(r.Context(), dep.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
