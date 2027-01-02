package gateway

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"obsignet/internal/vault"
)

type fakeEntries struct {
	calls   []string
	answer  []byte
	err     error
	partial bool
}

func (f *fakeEntries) did(call string, args ...any) ([]byte, error) {
	f.calls = append(f.calls, strings.TrimSpace(call+" "+fmt.Sprint(args...)))
	return f.answer, f.err
}

func (f *fakeEntries) ListChildren(_ vault.Request, parent string) ([]byte, error) {
	return f.did("ListChildren", parent)
}
func (f *fakeEntries) ListTrash(vault.Request) ([]byte, error) { return f.did("ListTrash") }
func (f *fakeEntries) MakeFolder(_ context.Context, _ vault.Request, parent string) ([]byte, error) {
	return f.did("MakeFolder", parent)
}
func (f *fakeEntries) Rename(_ context.Context, _ vault.Request, entry string) ([]byte, error) {
	return f.did("Rename", entry)
}
func (f *fakeEntries) Move(_ context.Context, _ vault.Request, entry string) ([]byte, error) {
	return f.did("Move", entry)
}
func (f *fakeEntries) Delete(_ context.Context, _ vault.Request, entry string) ([]byte, error) {
	return f.did("Delete", entry)
}
func (f *fakeEntries) Restore(_ context.Context, _ vault.Request, entry string) ([]byte, error) {
	return f.did("Restore", entry)
}
func (f *fakeEntries) TrashEach(context.Context, vault.Request) ([]byte, bool, error) {
	answer, err := f.did("TrashEach")
	return answer, f.partial, err
}
func (f *fakeEntries) RestoreEach(context.Context, vault.Request) ([]byte, bool, error) {
	answer, err := f.did("RestoreEach")
	return answer, f.partial, err
}
func (f *fakeEntries) Purge(_ context.Context, _ vault.Request, entry string) ([]byte, error) {
	return f.did("Purge", entry)
}
func (f *fakeEntries) EmptyTrash(context.Context, vault.Request) ([]byte, error) {
	return f.did("EmptyTrash")
}
func (f *fakeEntries) ListVersions(_ vault.Request, entry string) ([]byte, error) {
	return f.did("ListVersions", entry)
}
func (f *fakeEntries) SetNeverCold(_ context.Context, _ vault.Request, entry string) ([]byte, error) {
	return f.did("SetNeverCold", entry)
}
func (f *fakeEntries) SetColdTier(context.Context, vault.Request) ([]byte, error) {
	return f.did("SetColdTier")
}
func (f *fakeEntries) Opened(_ vault.Request, entry string) ([]byte, error) {
	return f.did("Opened", entry)
}
func (f *fakeEntries) AddThumbnail(_ context.Context, _ vault.Request, entry, version string) ([]byte, error) {
	return f.did("AddThumbnail", entry+" "+version)
}

func (f *fakeEntries) RestoreVersion(_ context.Context, _ vault.Request, entry, version string) ([]byte, error) {
	return f.did("RestoreVersion", entry+" "+version)
}
func (f *fakeEntries) Mirror(_ context.Context, _ vault.Request, entry string, marked bool) ([]byte, error) {
	return f.did("Mirror", entry+" "+fmt.Sprint(marked))
}
func (f *fakeEntries) StartGoogle(vault.Request) ([]byte, error) { return f.did("StartGoogle") }
func (f *fakeEntries) AddAccount(context.Context, vault.Request) ([]byte, error) {
	return f.did("AddAccount")
}
func (f *fakeEntries) AccountCode(_ context.Context, _ vault.Request, token string) ([]byte, error) {
	return f.did("AccountCode", token)
}
func (f *fakeEntries) AccountPassword(_ context.Context, _ vault.Request, token string) ([]byte, error) {
	return f.did("AccountPassword", token)
}
func (f *fakeEntries) SetAccountName(_ context.Context, _ vault.Request, account string) ([]byte, error) {
	return f.did("SetAccountName", account)
}
func (f *fakeEntries) SetAccountOrder(context.Context, vault.Request) ([]byte, error) {
	return f.did("SetAccountOrder")
}

func (f *fakeEntries) SetDraining(_ context.Context, _ vault.Request, account string) ([]byte, error) {
	return f.did("SetDraining", account)
}
func (f *fakeEntries) TestSpeed(_ vault.Request, account string) ([]byte, error) {
	return f.did("TestSpeed", account)
}

func (f *fakeEntries) SetJournal(_ vault.Request, account string) ([]byte, error) {
	return f.did("SetJournal", account)
}

func (f *fakeEntries) RetryAccount(_ context.Context, _ vault.Request, account string) ([]byte, error) {
	return f.did("RetryAccount", account)
}
func (f *fakeEntries) ChangeAccountPassword(_ context.Context, _ vault.Request, account string) ([]byte, error) {
	return f.did("ChangeAccountPassword", account)
}
func (f *fakeEntries) SetArchive(_ context.Context, _ vault.Request) ([]byte, error) {
	return f.did("SetArchive")
}
func (f *fakeEntries) SetMirrorTarget(_ context.Context, _ vault.Request) ([]byte, error) {
	return f.did("SetMirrorTarget")
}

func (f *fakeEntries) SetLimit(_ context.Context, _ vault.Request, account string) ([]byte, error) {
	return f.did("SetLimit", account)
}

func (f *fakeEntries) RemoveBackend(_ context.Context, _ vault.Request) ([]byte, error) {
	return f.did("RemoveBackend")
}

func (f *fakeEntries) RemoveAccount(_ context.Context, _ vault.Request, account string) ([]byte, error) {
	return f.did("RemoveAccount", account)
}
func (f *fakeEntries) Stored(_ vault.Request, entry string) ([]byte, error) {
	return f.did("Stored", entry)
}

func (f *fakeEntries) SetOneCopyWhere(_ context.Context, _ vault.Request, entry string) ([]byte, error) {
	return f.did("SetOneCopyWhere", entry)
}

func (f *fakeEntries) SetOneCopy(_ context.Context, _ vault.Request, entry string) ([]byte, error) {
	return f.did("SetOneCopy", entry)
}

func (f *fakeEntries) SetArchived(_ context.Context, _ vault.Request, entry string) ([]byte, error) {
	return f.did("SetArchived", entry)
}
func (f *fakeEntries) CreateCompartment(context.Context, vault.Request) ([]byte, error) {
	return f.did("CreateCompartment")
}
func (f *fakeEntries) ListCompartments(vault.Request) ([]byte, error) {
	return f.did("ListCompartments")
}
func (f *fakeEntries) AddGuest(_ context.Context, _ vault.Request, id string) ([]byte, error) {
	return f.did("AddGuest", id)
}
func (f *fakeEntries) IsGuest(email string) bool                           { return email == guest }
func (f *fakeEntries) Copy(context.Context, vault.Request) ([]byte, error) { return f.did("Copy") }
func (f *fakeEntries) Settings(vault.Request) ([]byte, error)              { return f.did("Settings") }
func (f *fakeEntries) SetSettings(context.Context, vault.Request) ([]byte, error) {
	return f.did("SetSettings")
}
func (f *fakeEntries) RenameCompartment(_ context.Context, _ vault.Request, id string) ([]byte, error) {
	return f.did("RenameCompartment", id)
}
func (f *fakeEntries) MirrorCompartment(_ context.Context, _ vault.Request, id string, marked bool) ([]byte, error) {
	return f.did("MirrorCompartment", id, marked)
}
func (f *fakeEntries) ShredCompartment(_ context.Context, _ vault.Request, id string) ([]byte, error) {
	return f.did("ShredCompartment", id)
}

func TestEachRouteReachesItsOperation(t *testing.T) {
	for route, want := range map[string]string{
		"POST /entries/root/children":         "ListChildren root",
		"POST /entries/e/folders":             "MakeFolder e",
		"POST /entries/e/rename":              "Rename e",
		"POST /entries/e/move":                "Move e",
		"DELETE /entries/e":                   "Delete e",
		"POST /entries/e/restore":             "Restore e",
		"POST /entries/e/purge":               "Purge e",
		"POST /trash":                         "ListTrash",
		"DELETE /trash":                       "EmptyTrash",
		"GET /entries/e/versions":             "ListVersions e",
		"POST /entries/e/versions/v/restore":  "RestoreVersion e v",
		"PUT /entries/e/versions/v/thumbnail": "AddThumbnail e v",
		"PUT /entries/e/mirror":               "Mirror e true",
		"DELETE /entries/e/mirror":            "Mirror e false",
		"PUT /entries/e/one-copy":             "SetOneCopy e",
		"PUT /entries/e/one-copy-where":       "SetOneCopyWhere e",
		"PUT /entries/e/archive":              "SetArchived e",
		"PUT /entries/e/never-cold":           "SetNeverCold e",
		"PUT /cold-tier":                      "SetColdTier",
		"POST /entries/e/stored":              "Stored e",
		"POST /entries/e/opened":              "Opened e",
		"POST /accounts/old/remove":           "RemoveAccount old",
		"PUT /accounts/old/limit":             "SetLimit old",
		"PUT /accounts/old/name":              "SetAccountName old",
		"PUT /backend/name":                   "SetAccountName",
		"PUT /accounts/order":                 "SetAccountOrder",
		"PUT /backend/draining":               "SetDraining",
		"PUT /accounts/old/draining":          "SetDraining old",
		"POST /accounts/old/retry":            "RetryAccount old",
		"POST /accounts/old/speed-test":       "TestSpeed old",
		"POST /backend/speed-test":            "TestSpeed",
		"PUT /accounts/old/journal":           "SetJournal old",
		"PUT /backend/journal":                "SetJournal",
		"PUT /accounts/old/password":          "ChangeAccountPassword old",
		"POST /backend/remove":                "RemoveBackend",
		"PUT /archive":                        "SetArchive",
		"PUT /mirror-target":                  "SetMirrorTarget",
		"PUT /backend/limit":                  "SetLimit",
		"POST /accounts":                      "AddAccount",
		"POST /accounts/google":               "StartGoogle",
		"POST /accounts/t/code":               "AccountCode t",
		"POST /accounts/t/password":           "AccountPassword t",
		"POST /compartments":                  "CreateCompartment",
		"POST /compartments/list":             "ListCompartments",
		"POST /compartments/c/guests":         "AddGuest c",
		"POST /copies":                        "Copy",
		"DELETE /compartments/c":              "ShredCompartment c",
		"POST /compartments/c/rename":         "RenameCompartment c",
		"PUT /compartments/c/mirror":          "MirrorCompartment ctrue",
		"DELETE /compartments/c/mirror":       "MirrorCompartment cfalse",
		"POST /settings":                      "Settings",
		"PUT /settings":                       "SetSettings",
		"PUT /compartments/c/settings":        "SetSettings",
	} {
		v := &fakeVault{}
		method, path, _ := strings.Cut(route, " ")
		rec := serve(Handler(v, app), uploadRequest(method, path, "sealed", nil))
		if rec.Code != http.StatusNoContent || len(v.calls) != 1 || v.calls[0] != want {
			t.Errorf("%s: %d, called %q", route, rec.Code, v.calls)
		}
	}
}

func TestSealedAnswersAndRefusals(t *testing.T) {
	v := &fakeVault{fakeEntries: fakeEntries{answer: []byte("sealed page")}}
	rec := serve(Handler(v, app), uploadRequest("POST", "/trash", "", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "sealed page" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("= %d %q", rec.Code, rec.Body)
	}
	v = &fakeVault{fakeEntries: fakeEntries{answer: []byte("sealed copy")}}
	if rec := serve(Handler(v, app), uploadRequest("POST", "/copies", "", nil)); rec.Code != http.StatusAccepted || rec.Body.String() != "sealed copy" {
		t.Errorf("copy = %d %q", rec.Code, rec.Body)
	}
	v = &fakeVault{fakeEntries: fakeEntries{err: vault.ErrRefused}}
	if rec := serve(Handler(v, app), uploadRequest("POST", "/entries/e/move", "", nil)); rec.Code != http.StatusConflict {
		t.Errorf("refused move = %d", rec.Code)
	}
	for err, want := range map[error]int{vault.ErrAccountLogin: http.StatusUnprocessableEntity, vault.ErrSameLogin: http.StatusConflict, vault.ErrAccountTooManyTries: http.StatusTooManyRequests} {
		v = &fakeVault{fakeEntries: fakeEntries{err: err}}
		if rec := serve(Handler(v, app), uploadRequest("POST", "/accounts/t/code", "", nil)); rec.Code != want {
			t.Errorf("%v = %d", err, rec.Code)
		}
	}
}

func TestBulkTrashAndRestoreAnswer207WhenSomeAreLeftAlone(t *testing.T) {
	for _, path := range []string{"/entries/trash", "/entries/restore"} {
		v := &fakeVault{fakeEntries: fakeEntries{answer: []byte("sealed")}}
		if rec := serve(Handler(v, app), uploadRequest("POST", path, "", nil)); rec.Code != http.StatusOK || rec.Body.String() != "sealed" {
			t.Errorf("%s all = %d %q", path, rec.Code, rec.Body)
		}
		v = &fakeVault{fakeEntries: fakeEntries{answer: []byte("sealed failed"), partial: true}}
		if rec := serve(Handler(v, app), uploadRequest("POST", path, "", nil)); rec.Code != http.StatusMultiStatus || rec.Body.String() != "sealed failed" {
			t.Errorf("%s some = %d %q", path, rec.Code, rec.Body)
		}
		v = &fakeVault{fakeEntries: fakeEntries{err: vault.ErrLocked}}
		if rec := serve(Handler(v, app), uploadRequest("POST", path, "", nil)); rec.Code != http.StatusLocked {
			t.Errorf("%s locked = %d", path, rec.Code)
		}
	}
}
