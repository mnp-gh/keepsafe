package gateway

import (
	"context"
	"net/http"

	"keepsafe/internal/vault"
)

// Entries is what the Files API routes need: browse and organise the drive
// (ADR-0006). Every body, both ways, is sealed for its request.
type Entries interface {
	ListChildren(request vault.Request, parent string) ([]byte, error)
	ListTrash(request vault.Request) ([]byte, error)
	MakeFolder(ctx context.Context, request vault.Request, parent string) ([]byte, error)
	Rename(ctx context.Context, request vault.Request, entry string) ([]byte, error)
	Move(ctx context.Context, request vault.Request, entry string) ([]byte, error)
	Delete(ctx context.Context, request vault.Request, entry string) ([]byte, error)
	Restore(ctx context.Context, request vault.Request, entry string) ([]byte, error)
	Purge(ctx context.Context, request vault.Request, entry string) ([]byte, error)
	EmptyTrash(ctx context.Context, request vault.Request) ([]byte, error)
	ListVersions(request vault.Request, entry string) ([]byte, error)
	RestoreVersion(ctx context.Context, request vault.Request, entry, version string) ([]byte, error)
	Mirror(ctx context.Context, request vault.Request, entry string, marked bool) ([]byte, error)
}

// Compartments is what the Compartment routes need (ADR-0010).
type Compartments interface {
	CreateCompartment(ctx context.Context, request vault.Request) ([]byte, error)
	ListCompartments(request vault.Request) ([]byte, error)
	AddGuest(ctx context.Context, request vault.Request, id string) ([]byte, error)
	HandCompartment(ctx context.Context, request vault.Request, id string) ([]byte, error)
}

// compartmentRoutes adds the Compartment routes. URLs carry only
// Compartment IDs.
func compartmentRoutes(mux *http.ServeMux, v Compartments) {
	mux.HandleFunc("POST /compartments", sealed(func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.CreateCompartment(r.Context(), q)
	}))
	mux.HandleFunc("POST /compartments/list", sealed(func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.ListCompartments(q)
	}))
	mux.HandleFunc("POST /compartments/{id}/guests", sealed(func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.AddGuest(r.Context(), q, r.PathValue("id"))
	}))
	mux.HandleFunc("POST /compartments/{id}/owner", sealed(func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.HandCompartment(r.Context(), q, r.PathValue("id"))
	}))
}

// entryRoutes adds the Files API, one route per operation. URLs carry only
// Entry and Version IDs; "root" is the drive's root.
func entryRoutes(mux *http.ServeMux, v Entries) {
	route := func(pattern string, do func(r *http.Request, request vault.Request) ([]byte, error)) {
		mux.HandleFunc(pattern, sealed(do))
	}
	route("POST /entries/{entry}/children", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.ListChildren(q, r.PathValue("entry"))
	})
	route("POST /entries/{entry}/folders", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.MakeFolder(r.Context(), q, r.PathValue("entry"))
	})
	route("POST /entries/{entry}/rename", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.Rename(r.Context(), q, r.PathValue("entry"))
	})
	route("POST /entries/{entry}/move", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.Move(r.Context(), q, r.PathValue("entry"))
	})
	route("DELETE /entries/{entry}", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.Delete(r.Context(), q, r.PathValue("entry"))
	})
	route("POST /entries/{entry}/restore", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.Restore(r.Context(), q, r.PathValue("entry"))
	})
	route("POST /entries/{entry}/purge", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.Purge(r.Context(), q, r.PathValue("entry"))
	})
	route("POST /trash", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.ListTrash(q)
	})
	route("DELETE /trash", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.EmptyTrash(r.Context(), q)
	})
	route("GET /entries/{entry}/versions", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.ListVersions(q, r.PathValue("entry"))
	})
	route("POST /entries/{entry}/versions/{version}/restore", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.RestoreVersion(r.Context(), q, r.PathValue("entry"), r.PathValue("version"))
	})
	route("PUT /entries/{entry}/mirror", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.Mirror(r.Context(), q, r.PathValue("entry"), true)
	})
	route("DELETE /entries/{entry}/mirror", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.Mirror(r.Context(), q, r.PathValue("entry"), false)
	})
}

// sealed serves a request whose body and answer are sealed: 200 with the
// sealed answer, or 204 when there is none.
func sealed(do func(r *http.Request, request vault.Request) ([]byte, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		request, ok := sealedRequest(w, r, maxBody)
		if !ok {
			return
		}
		answer, err := do(r, request)
		if err != nil {
			fail(w, err)
			return
		}
		if answer == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(answer)
	}
}
