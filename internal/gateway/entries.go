package gateway

import (
	"context"
	"net/http"

	"obsignet/internal/vault"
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
	TrashEach(ctx context.Context, request vault.Request) ([]byte, bool, error)
	RestoreEach(ctx context.Context, request vault.Request) ([]byte, bool, error)
	Purge(ctx context.Context, request vault.Request, entry string) ([]byte, error)
	EmptyTrash(ctx context.Context, request vault.Request) ([]byte, error)
	ListVersions(request vault.Request, entry string) ([]byte, error)
	RestoreVersion(ctx context.Context, request vault.Request, entry, version string) ([]byte, error)
	AddThumbnail(ctx context.Context, request vault.Request, entry, version string) ([]byte, error)
	Mirror(ctx context.Context, request vault.Request, entry string, marked bool) ([]byte, error)
	SetOneCopy(ctx context.Context, request vault.Request, entry string) ([]byte, error)
	SetOneCopyWhere(ctx context.Context, request vault.Request, entry string) ([]byte, error)
	Stored(request vault.Request, entry string) ([]byte, error)
	Settings(request vault.Request) ([]byte, error)
	SetSettings(ctx context.Context, request vault.Request) ([]byte, error)
	RemoveAccount(ctx context.Context, request vault.Request, account string) ([]byte, error)
	SetLimit(ctx context.Context, request vault.Request, account string) ([]byte, error)
	SetAccountName(ctx context.Context, request vault.Request, account string) ([]byte, error)
	SetTelegramDraining(ctx context.Context, request vault.Request) ([]byte, error)
	StartGoogle(request vault.Request) ([]byte, error)
}

// Compartments is what the Compartment routes need (ADR-0010).
type Compartments interface {
	CreateCompartment(ctx context.Context, request vault.Request) ([]byte, error)
	ListCompartments(request vault.Request) ([]byte, error)
	AddGuest(ctx context.Context, request vault.Request, id string) ([]byte, error)
	HandCompartment(ctx context.Context, request vault.Request, id string) ([]byte, error)
	// IsGuest says whether email is a Guest of any Compartment.
	IsGuest(email string) bool
	Copy(ctx context.Context, request vault.Request) ([]byte, error)
	ShredCompartment(ctx context.Context, request vault.Request, id string) ([]byte, error)
	RenameCompartment(ctx context.Context, request vault.Request, id string) ([]byte, error)
}

// compartmentRoutes adds the Compartment routes: listing through guests,
// the rest through owner. URLs carry only Compartment IDs.
func compartmentRoutes(owner, guests func(string, http.HandlerFunc), v Compartments) {
	owner("POST /compartments", sealed(func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.CreateCompartment(r.Context(), q)
	}))
	guests("POST /compartments/list", sealed(func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.ListCompartments(q)
	}))
	owner("POST /compartments/{id}/guests", sealed(func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.AddGuest(r.Context(), q, r.PathValue("id"))
	}))
	owner("POST /compartments/{id}/keeper", sealed(func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.HandCompartment(r.Context(), q, r.PathValue("id"))
	}))
	// The Vault lets only the Owner and the Keeper through.
	guests("DELETE /compartments/{id}", sealed(func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.ShredCompartment(r.Context(), q, r.PathValue("id"))
	}))
	owner("POST /compartments/{id}/rename", sealed(func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.RenameCompartment(r.Context(), q, r.PathValue("id"))
	}))
	// A copy is Stored in the background, so it answers 202.
	owner("POST /copies", sealedWith(http.StatusAccepted, func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.Copy(r.Context(), q)
	}))
}

// entryRoutes adds the Files API, one route per operation. URLs carry only
// Entry and Version IDs; "root" is the drive's root.
func entryRoutes(handle func(string, http.HandlerFunc), v Entries) {
	route := func(pattern string, do func(r *http.Request, request vault.Request) ([]byte, error)) {
		handle(pattern, sealed(do))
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
	// Bulk Delete and Restore answer 207 when they left some Entries alone (#287).
	bulk := func(pattern string, do func(context.Context, vault.Request) ([]byte, bool, error)) {
		handle(pattern, func(w http.ResponseWriter, r *http.Request) {
			request, ok := sealedRequest(w, r, maxBody)
			if !ok {
				return
			}
			answer, partial, err := do(r.Context(), request)
			if err != nil {
				fail(w, r, err)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Cache-Control", "no-store")
			if partial {
				w.WriteHeader(http.StatusMultiStatus)
			}
			w.Write(answer)
		})
	}
	bulk("POST /entries/trash", v.TrashEach)
	bulk("POST /entries/restore", v.RestoreEach)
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
	route("PUT /entries/{entry}/versions/{version}/thumbnail", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.AddThumbnail(r.Context(), q, r.PathValue("entry"), r.PathValue("version"))
	})
	route("PUT /entries/{entry}/mirror", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.Mirror(r.Context(), q, r.PathValue("entry"), true)
	})
	route("DELETE /entries/{entry}/mirror", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.Mirror(r.Context(), q, r.PathValue("entry"), false)
	})
	route("POST /entries/{entry}/stored", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.Stored(q, r.PathValue("entry"))
	})
	route("PUT /entries/{entry}/one-copy-where", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetOneCopyWhere(r.Context(), q, r.PathValue("entry"))
	})
	route("PUT /entries/{entry}/one-copy", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetOneCopy(r.Context(), q, r.PathValue("entry"))
	})
	route("POST /accounts/google", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.StartGoogle(q)
	})
	route("POST /accounts/{account}/remove", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.RemoveAccount(r.Context(), q, r.PathValue("account"))
	})
	route("PUT /accounts/{account}/limit", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetLimit(r.Context(), q, r.PathValue("account"))
	})
	route("PUT /accounts/{account}/name", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetAccountName(r.Context(), q, r.PathValue("account"))
	})
	route("PUT /telegram/draining", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetTelegramDraining(r.Context(), q)
	})
	route("PUT /telegram/name", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetAccountName(r.Context(), q, "") // Telegram's, account "" (#457)
	})
	route("PUT /telegram/limit", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetLimit(r.Context(), q, "") // Telegram's, account "" (#451)
	})
	route("POST /settings", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.Settings(q)
	})
	route("PUT /settings", func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.SetSettings(r.Context(), q)
	})
}

// sealed serves a request whose body and answer are sealed: 200 with the
// sealed answer, or 204 when there is none.
func sealed(do func(r *http.Request, request vault.Request) ([]byte, error)) http.HandlerFunc {
	return sealedWith(http.StatusOK, do)
}

// sealedWith is sealed answering status instead of 200.
func sealedWith(status int, do func(r *http.Request, request vault.Request) ([]byte, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		request, ok := sealedRequest(w, r, maxBody)
		if !ok {
			return
		}
		answer, err := do(r, request)
		if err != nil {
			fail(w, r, err)
			return
		}
		if answer == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		w.Write(answer)
	}
}
