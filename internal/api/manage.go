package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"phpship/internal/runtime"
)

func (s *Server) registerManageRoutes(m *http.ServeMux) {
	m.HandleFunc("DELETE /api/projects/{id}", s.withUser(s.requireAdmin(s.handleDeleteProject)))
	m.HandleFunc("GET /api/me", s.withUser(s.handleMe))
	m.HandleFunc("GET /api/meta", s.handleMeta)
}

// handleDeleteProject removes a project: its data-service tenants go first,
// then its containers, images and storage volume, then its rows and logs.
func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	if len(s.provisioners) > 0 {
		if svcs, err := s.store.Services(p.ID); err == nil {
			for i := range svcs {
				if prov, ok := s.provisioners[svcs[i].Engine]; ok {
					_ = prov.Drop(r.Context(), &svcs[i])
				}
			}
		}
	}
	if s.deployer != nil {
		_ = s.deployer.Docker.RemoveContainer(r.Context(), runtime.WorkerContainerName(p.Slug))
	}
	rows, err := s.store.Deployments(p.ID, 100000)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	if s.deployer != nil {
		for _, d := range rows {
			if d.Container != "" {
				_ = s.deployer.Docker.RemoveContainer(r.Context(), d.Container)
			}
			_ = s.deployer.Docker.RemoveImage(r.Context(), runtime.ImageTag(p.Slug, d.ID))
			if s.deployer.LogDir != "" {
				_ = os.Remove(filepath.Join(s.deployer.LogDir, "deploy-"+strconv.FormatInt(d.ID, 10)+".log"))
			}
		}
		// Last: the persistent volume, once no container can hold it.
		_ = s.deployer.Docker.RemoveVolume(r.Context(), runtime.StorageVolumeName(p.Slug))
	}
	if err := s.store.DeleteProject(p.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	// csrf lets cookie clients (the dashboard) recover their token
	// after a reload; token clients get "" and need none.
	writeJSON(w, http.StatusOK, map[string]any{
		"id": u.ID, "email": u.Email, "role": u.Role, "csrf": csrfFrom(r),
	})
}

// handleMeta exposes the public app domain so the CLI can print URLs.
// It is intentionally unauthenticated: the domain is in every app URL.
func (s *Server) handleMeta(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"apps_domain": s.appsDomain})
}
