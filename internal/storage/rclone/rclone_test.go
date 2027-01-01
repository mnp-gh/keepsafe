package rclone

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"obsignet/internal/accounts"
	"os"
	"slices"
	"strings"
	"testing"

	"obsignet/internal/keys"
	"obsignet/internal/storage"
)

type fakeRC struct {
	calls   []string
	inputs  []map[string]any
	remotes []string
	fail    string
	noFree  bool
	dirs    []string
	held    map[string]map[string]string
	token   string
	refuse  string
}

func fakeObscure(value string) string { return "obscured:" + value }

func (rc *fakeRC) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if user, password, _ := r.BasicAuth(); user != "obsignet" || password != "pw" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	command := strings.TrimPrefix(r.URL.Path, "/")
	var in map[string]any
	json.NewDecoder(r.Body).Decode(&in)
	rc.calls = append(rc.calls, command)
	rc.inputs = append(rc.inputs, in)
	name, _ := in["name"].(string)
	if rc.fail == command || rc.fail == command+":"+name {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": "it broke"})
		return
	}
	switch command {
	case "config/create":
		rc.remotes = append(rc.remotes, name)
		rc.create(name, in)
	case "config/delete":
		rc.remotes = slices.DeleteFunc(rc.remotes, func(r string) bool { return r == name })
	case "config/listremotes":
		json.NewEncoder(w).Encode(map[string][]string{"remotes": rc.remotes})
		return
	case "config/get":
		held := map[string]string{"type": "drive"}
		for option, value := range rc.held[name] {
			held[option] = value
		}
		if rc.token != "" {
			held["token"] = rc.token
		}
		json.NewEncoder(w).Encode(held)
		return
	case "operations/about":
		remote, _, _ := strings.Cut(in["fs"].(string), ":")
		if rc.refuse != "" {
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]string{"error": rc.refuse})
			return
		}
		if password, ok := rc.held[remote]["password"]; ok && password != fakeObscure("app") {
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]string{"error": "401 Unauthorized"})
			return
		}
		if rc.noFree {
			w.Write([]byte(`{"total":1}`))
		} else {
			w.Write([]byte(`{"total":16106127360,"used":10737418240,"free":5368709120}`))
		}
		return
	case "operations/list":
		var list []map[string]any
		for _, dir := range rc.dirs {
			list = append(list, map[string]any{"Name": dir, "IsDir": true})
		}
		json.NewEncoder(w).Encode(map[string]any{"list": list})
		return
	case "serve/start":
		json.NewEncoder(w).Encode(map[string]string{"id": "s3-1", "addr": "[::]:8080"})
		return
	}
	w.Write([]byte("{}"))
}

func (rc *fakeRC) create(name string, in map[string]any) {
	if rc.held == nil {
		rc.held = map[string]map[string]string{}
	}
	opt, _ := in["opt"].(map[string]any)
	parameters, _ := in["parameters"].(map[string]any)
	rc.held[name] = map[string]string{}
	for option, value := range parameters {
		rc.held[name][option] = value.(string)
		if option == "password" && opt["noObscure"] != true {
			rc.held[name][option] = fakeObscure(value.(string))
		}
	}
}

func sidecar(t *testing.T, rc *fakeRC) Sidecar {
	server := httptest.NewServer(rc)
	t.Cleanup(server.Close)
	return Sidecar{RC: server.URL, S3: "rclone:8080", User: "obsignet", Password: "pw"}
}

var testAccounts = []accounts.Account{
	{ID: "gdrive", Type: "drive", Options: map[string]string{"token": "t"}},
	{ID: "b2-free", Type: "b2", Options: map[string]string{"account": "a", "key": "k"}},
}

func TestStartThenStop(t *testing.T) {
	rc := &fakeRC{remotes: []string{"left-over"}}
	pool, err := sidecar(t, rc).start(t.Context(), testAccounts)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"serve/stopall", "config/listremotes", "config/delete", "config/create", "config/get", "operations/list", "config/create", "config/get", "config/create", "serve/start"}
	if !slices.Equal(rc.calls, want) {
		t.Fatalf("calls %v, want %v", rc.calls, want)
	}
	if got := rc.inputs[3]; got["name"] != "acct-gdrive" || got["type"] != "drive" || got["parameters"].(map[string]any)["token"] != "t" {
		t.Errorf("account remote: %v", got)
	}
	if got := rc.inputs[8]["parameters"].(map[string]any)["upstreams"]; got != "gdrive=acct-gdrive:Obsignet b2-free=acct-b2-free:" {
		t.Errorf("combine upstreams %q", got)
	}
	serve := rc.inputs[9]
	keys := serve["auth_key"].([]any)
	keyID, secret, _ := strings.Cut(keys[0].(string), ",")
	if serve["fs"] != "pool:" || serve["addr"] != ":8080" || len(keyID) != 20 || len(secret) != 40 {
		t.Errorf("serve/start %v", serve)
	}

	rc.token = `{"access_token":"new"}`
	options, err := pool.Options(t.Context(), "gdrive")
	if err != nil || options["token"] != `{"access_token":"new"}` || options["type"] != "" {
		t.Errorf("Options = %v, %v", options, err)
	}
	if rc.inputs[10]["name"] != "acct-gdrive" {
		t.Errorf("config/get %v", rc.inputs[10])
	}

	if err := pool.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(rc.remotes) != 0 || !slices.Contains(rc.calls, "serve/stop") {
		t.Errorf("after Stop: remotes %v, calls %v", rc.remotes, rc.calls)
	}

	again, _ := sidecar(t, &fakeRC{}).start(t.Context(), testAccounts)
	if again.client.EndpointURL() == nil || keyID == "" {
		t.Fatal("no client")
	}
}

func TestStartRefusesBadAccounts(t *testing.T) {
	rc := &fakeRC{}
	for _, bad := range [][]accounts.Account{nil, {{ID: "Drive", Type: "drive"}}, {{ID: "a", Type: "drive"}}, {{ID: "pool_1", Type: "drive"}}} {
		if _, err := sidecar(t, rc).start(t.Context(), bad); err == nil {
			t.Errorf("Start(%v) succeeded", bad)
		}
	}
	if len(rc.calls) != 0 {
		t.Errorf("called the sidecar: %v", rc.calls)
	}
}

// A Start that fails half way leaves nothing behind in the sidecar.
func TestAFailedStartCleansUp(t *testing.T) {
	for _, fail := range []string{"config/create:acct-b2-free", "serve/start"} {
		rc := &fakeRC{fail: fail}
		_, err := sidecar(t, rc).start(t.Context(), testAccounts)
		if err == nil || !strings.Contains(err.Error(), "it broke") {
			t.Errorf("%s: err = %v", fail, err)
		}
		if len(rc.remotes) != 0 {
			t.Errorf("%s: left remotes %v", fail, rc.remotes)
		}
	}
}

// Check signs in through a remote of its own and leaves none behind, whether
// the account answers or not (#555).
func TestCheckLeavesNoRemote(t *testing.T) {
	account := accounts.Account{ID: "koofr-1", Type: "koofr", Options: map[string]string{"provider": "koofr", "user": "me@example.com", "password": "app"}}
	for _, fail := range []string{"", "operations/about"} {
		rc := &fakeRC{fail: fail}
		err := sidecar(t, rc).Check(t.Context(), account)
		if (err != nil) != (fail != "") || len(rc.remotes) != 0 {
			t.Errorf("fail %q: err %v, remotes left %v", fail, err, rc.remotes)
		}
		name, _ := rc.inputs[0]["name"].(string)
		if !slices.Equal(rc.calls, []string{"config/create", "operations/about", "config/delete"}) || !strings.HasPrefix(name, checkPrefix) || rc.inputs[1]["fs"] != name+":" {
			t.Errorf("fail %q: calls %v, inputs %v", fail, rc.calls, rc.inputs)
		}
	}
}

// A started account given new secrets has its remote made again with them
// and signed in, and the S3 server restarts on it; one not started is
// refused (#601).
func TestRenewingAStartedAccount(t *testing.T) {
	rc := &fakeRC{}
	koofr := accounts.Account{ID: "koofr-1", Type: "koofr", Options: map[string]string{"user": "me@example.com", "password": "app"}}
	pool, err := sidecar(t, rc).start(t.Context(), []accounts.Account{testAccounts[0], koofr})
	if err != nil {
		t.Fatal(err)
	}
	rc.calls, rc.inputs = nil, nil
	if err := pool.Renew(t.Context(), koofr); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rc.calls, []string{"config/create", "config/get", "operations/about", "serve/stop", "fscache/clear", "serve/start"}) || rc.inputs[0]["name"] != "acct-koofr-1" {
		t.Errorf("calls %v, inputs %v", rc.calls, rc.inputs)
	}
	if err := pool.Renew(t.Context(), accounts.Account{ID: "other", Type: "koofr"}); err == nil {
		t.Error("renewed an account not started")
	}
}

// A password account, added, Locked and started again, still logs in: its
// password is never sealed again as the sidecar's obscured copy, and one
// sealed that way before is used as it is (#578).
func TestAPasswordAccountLogsInAfterARestart(t *testing.T) {
	for _, sealed := range []string{"app", fakeObscure("app")} {
		key := keys.NewMasterKeys().BackendKeys(accounts.BackendName("koofr-1"))
		secrets := accounts.Secrets{DataDir: t.TempDir()}
		if err := secrets.Save("koofr-1", key, map[string]string{"password": sealed}); err != nil {
			t.Fatal(err)
		}
		for start := range 2 {
			values, err := secrets.Read("koofr-1", key)
			if err != nil {
				t.Fatal(err)
			}
			rc := &fakeRC{}
			pool, err := sidecar(t, rc).start(t.Context(), []accounts.Account{{ID: "koofr-1", Type: "koofr", Options: map[string]string{"user": "me@example.com", "password": values["password"]}}})
			if err != nil {
				t.Fatal(err)
			}
			if err := sidecar(t, rc).call(t.Context(), "operations/about", map[string]string{"fs": "acct-koofr-1:"}, nil); err != nil {
				t.Errorf("sealed %q, start %d: %v", sealed, start, err)
			}
			options, err := pool.Options(t.Context(), "koofr-1")
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := options["password"]; ok {
				t.Errorf("Options hold the password: %v", options)
			}
			if err := secrets.Keep("koofr-1", key, options); err != nil {
				t.Fatal(err)
			}
			pool.Stop(t.Context())
		}
		if values, _ := secrets.Read("koofr-1", key); values["password"] != sealed {
			t.Errorf("sealed %q, then %q", sealed, values["password"])
		}
	}
}

// A password refused both ways leaves the account out, refused, after one
// sign-in each way: nothing signs in with it again this Start (#598).
func TestAPasswordRefusedBothWaysIsLeftOut(t *testing.T) {
	rc := &fakeRC{}
	_, err := sidecar(t, rc).start(t.Context(), []accounts.Account{{ID: "koofr-1", Type: "koofr", Options: map[string]string{"password": "wrong"}}})
	if !errors.Is(err, accounts.ErrRefused) || errors.Is(err, accounts.ErrTooManyTries) {
		t.Fatalf("err = %v", err)
	}
	if got := count(rc.calls, "operations/about"); got != 2 || count(rc.calls, "operations/list") != 0 || len(rc.remotes) != 0 {
		t.Errorf("signed in %d times; calls %v, remotes %v", got, rc.calls, rc.remotes)
	}
}

// Too many tries is the answer however the password is read, so the other
// reading isn't tried (#598).
func TestTooManyTriesSignsInOnce(t *testing.T) {
	rc := &fakeRC{refuse: "failed to get Fs: 429 Too Many Requests: Too many login retries"}
	pool, err := sidecar(t, rc).start(t.Context(), append([]accounts.Account{{ID: "koofr-1", Type: "koofr", Options: map[string]string{"password": "app"}}}, testAccounts...))
	if err != nil {
		t.Fatal(err)
	}
	if left := pool.Left()["koofr-1"]; !errors.Is(left, accounts.ErrTooManyTries) || !errors.Is(left, accounts.ErrRefused) {
		t.Errorf("left: %v", left)
	}
	if got := count(rc.calls, "operations/about"); got != 1 || slices.Contains(pool.accounts, "koofr-1") {
		t.Errorf("signed in %d times; started %v", got, pool.accounts)
	}
}

// The reading of a sealed password that signed in is told to the Gateway,
// which keeps it, and a Start given it signs in once (#598).
func TestTheReadingThatWorkedIsTriedFirst(t *testing.T) {
	rc := &fakeRC{}
	side := sidecar(t, rc)
	var told []bool
	account := accounts.Account{ID: "koofr-1", Type: "koofr", Options: map[string]string{"password": fakeObscure("app")}, SignedIn: func(asSaved bool) { told = append(told, asSaved) }}
	for start, want := range []int{2, 1} {
		rc.calls = nil
		pool, err := side.start(t.Context(), []accounts.Account{account})
		if err != nil {
			t.Fatal(err)
		}
		if got := count(rc.calls, "operations/about"); got != want {
			t.Errorf("start %d: signed in %d times, want %d: %v", start, got, want, rc.calls)
		}
		pool.Stop(t.Context())
		account.AsSaved = told[len(told)-1]
	}
	if !slices.Equal(told, []bool{true, true}) {
		t.Errorf("told %v", told)
	}
}

func count(calls []string, command string) int {
	n := 0
	for _, call := range calls {
		if call == command {
			n++
		}
	}
	return n
}

func TestAWrongPasswordFails(t *testing.T) {
	side := sidecar(t, &fakeRC{})
	side.Password = "wrong"
	if _, err := side.start(t.Context(), testAccounts); err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("err = %v", err)
	}
}

// TestWithTheRealSidecar runs against a real `rclone rcd`, given as
// OBSIGNET_RCLONE_RC (its rc URL, user obsignet, password pw) and
// OBSIGNET_RCLONE_S3 (host:port its S3 server will listen on), for
// checking each rclone upgrade, since `serve s3` is Experimental:
//
//	docker run --rm -p 5572:5572 -p 8080:8080 -e RCLONE_RC_USER=obsignet \
//	  -e RCLONE_RC_PASS=pw <image> rcd --rc-addr=:5572 --config=""
func TestWithTheRealSidecar(t *testing.T) {
	rcURL, s3Addr := os.Getenv("OBSIGNET_RCLONE_RC"), os.Getenv("OBSIGNET_RCLONE_S3")
	if rcURL == "" || s3Addr == "" {
		t.Skip("OBSIGNET_RCLONE_RC and OBSIGNET_RCLONE_S3 not set")
	}
	ctx := context.Background()
	side := Sidecar{RC: rcURL, S3: s3Addr, User: "obsignet", Password: "pw"}
	pool, err := side.start(ctx, []accounts.Account{{ID: "one", Type: "memory"}, {ID: "two", Type: "memory"}})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Stop(ctx)

	one, two := pool.Store("one", "drive-content"), pool.Store("two", "drive-content")
	data := []byte("a sealed piece of a Chunk")
	if _, err := one.Put(ctx, "piece-0", bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	if got, err := one.Get(ctx, "piece-0", 2, 6); err != nil || string(got) != "sealed" {
		t.Errorf("ranged Get = %q, %v", got, err)
	}
	if _, err := two.Get(ctx, "never-there", 0, 1); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("missing object's Get = %v, want ErrNotFound", err)
	}
	if listed, err := one.List(ctx); err != nil || len(listed) != 1 || listed[0].Size != int64(len(data)) {
		t.Errorf("List = %v, %v", listed, err)
	}
	if names, err := pool.Names(ctx, "one"); err != nil || !slices.Contains(names, "drive-content") {
		t.Errorf("Names = %v, %v", names, err)
	}
	if err := one.Delete(ctx, "piece-0", "never-there"); err != nil {
		t.Errorf("Delete = %v", err)
	}
	if _, err := pool.Options(ctx, "one"); err != nil {
		t.Errorf("Options = %v", err)
	}
	one.Put(ctx, "piece-1", bytes.NewReader(data), int64(len(data)))
	if room, err := pool.Room(ctx, "one", 1000, false); err != nil || room != 1000-int64(len(data)) {
		t.Errorf("Room of a sized bucket = %d, %v", room, err)
	}
	if _, err := pool.Room(ctx, "one", 0, false); err == nil {
		t.Error("the memory backend reported free room")
	}
	one.Delete(ctx, "piece-1")

	if err := pool.Add(ctx, accounts.Account{ID: "three", Type: "memory"}); err != nil {
		t.Fatal(err)
	}
	three := pool.Store("three", "drive-content")
	if _, err := three.Put(ctx, "piece-3", bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatalf("Put on the added account: %v", err)
	}
	if got, err := three.Get(ctx, "piece-3", 0, int64(len(data))); err != nil || !bytes.Equal(got, data) {
		t.Errorf("Get on the added account = %q, %v", got, err)
	}
	if _, err := one.List(ctx); err != nil {
		t.Errorf("an earlier Store after Add: %v", err)
	}
	three.Delete(ctx, "piece-3")
	if err := pool.Add(ctx, accounts.Account{ID: "three", Type: "memory"}); err == nil {
		t.Error("added the same account twice")
	}

	second, err := side.start(ctx, []accounts.Account{{ID: "one", Type: "memory"}})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Stop(ctx)
	if _, err := one.List(ctx); err == nil {
		t.Error("the first Start's key still works")
	}
	if err := second.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := second.Store("one", "x").List(ctx); err == nil {
		t.Error("S3 still served after Stop")
	}
}

// Stores kept at a drive-like account's root move into the Obsignet folder
// at the next Start, still readable, and folders that aren't Stores stay
// where they are (#436).
func TestStoresMoveIntoTheFolderWithTheRealSidecar(t *testing.T) {
	rcURL, s3Addr := os.Getenv("OBSIGNET_RCLONE_RC"), os.Getenv("OBSIGNET_RCLONE_S3")
	if rcURL == "" || s3Addr == "" {
		t.Skip("OBSIGNET_RCLONE_RC and OBSIGNET_RCLONE_S3 not set")
	}
	ctx := context.Background()
	side := Sidecar{RC: rcURL, S3: s3Addr, User: "obsignet", Password: "pw"}
	account := []accounts.Account{{ID: "moving", Type: "memory"}}
	data := []byte("a sealed piece")

	before, err := side.start(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"0123456789abcdef", "0123456789abcdef.journal", "Photos"} {
		if _, err := before.Store("moving", name).Put(ctx, "piece", bytes.NewReader(data), int64(len(data))); err != nil {
			t.Fatal(err)
		}
	}
	before.Stop(ctx)

	folderTypes["memory"] = true
	defer delete(folderTypes, "memory")
	after, err := side.start(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	defer after.Stop(ctx)
	if len(after.Left()) != 0 {
		t.Fatalf("left out: %v", after.Left())
	}
	for _, name := range []string{"0123456789abcdef", "0123456789abcdef.journal"} {
		if got, err := after.Store("moving", name).Get(ctx, "piece", 0, int64(len(data))); err != nil || !bytes.Equal(got, data) {
			t.Errorf("%s after the move: %q, %v", name, got, err)
		}
	}
	var root struct {
		List []struct{ Name string } `json:"list"`
	}
	if err := side.call(ctx, "operations/list", map[string]any{"fs": accountPrefix + "moving:", "remote": "", "opt": map[string]bool{"dirsOnly": true}}, &root); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range root.List {
		names = append(names, entry.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{Folder, "Photos"}) {
		t.Errorf("the account's root holds %v, want only %s and Photos", names, Folder)
	}
}

// A drive-like account whose Stores can't be moved into the folder is left
// out, with why, and the rest start (#436).
func TestAnAccountThatCantMoveIsLeftOut(t *testing.T) {
	rc := &fakeRC{fail: "operations/list"}
	pool, err := sidecar(t, rc).start(t.Context(), testAccounts)
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Left()["gdrive"]; err == nil || !strings.Contains(err.Error(), Folder) {
		t.Errorf("Left = %v", pool.Left())
	}
	if !slices.Equal(pool.accounts, []string{"b2-free"}) || slices.Contains(rc.remotes, "acct-gdrive") {
		t.Errorf("accounts %v, remotes %v", pool.accounts, rc.remotes)
	}
}

func TestConfigure(t *testing.T) {
	sidecar, err := Configure(nil, "obsignet", "pass")
	if err != nil {
		t.Fatal(err)
	}
	if sidecar.RC != "http://obsignet-rclone:5572" || sidecar.S3 != "obsignet-rclone:8080" || sidecar.User != "obsignet" || sidecar.Password != "pass" {
		t.Errorf("defaults %+v", sidecar)
	}
	sidecar, err = Configure([]byte(`{"rc":"http://elsewhere:5572"}`), "obsignet", "pass")
	if err != nil {
		t.Fatal(err)
	}
	if sidecar.RC != "http://elsewhere:5572" || sidecar.S3 != "obsignet-rclone:8080" {
		t.Errorf("moved %+v", sidecar)
	}
	if _, err := Configure([]byte(`[]`), "obsignet", "pass"); err == nil {
		t.Error("configured from a bad section")
	}
}

// Removing an account deletes its Obsignet folder, or, on a bucket
// service, each of its Stores and nothing else (#545).
func TestDeletingAll(t *testing.T) {
	rc := &fakeRC{}
	pool, err := sidecar(t, rc).start(t.Context(), testAccounts)
	if err != nil {
		t.Fatal(err)
	}
	rc.dirs = []string{"0123456789abcdef", "0123456789abcdef.journal", "Photos"}
	rc.calls, rc.inputs = nil, nil
	if err := pool.DeleteAll(t.Context(), "gdrive"); err != nil {
		t.Fatal(err)
	}
	if err := pool.DeleteAll(t.Context(), "b2-free"); err != nil {
		t.Fatal(err)
	}
	var purged []string
	for i, call := range rc.calls {
		if call == "operations/purge" {
			purged = append(purged, rc.inputs[i]["fs"].(string)+rc.inputs[i]["remote"].(string))
		}
	}
	if want := []string{"acct-gdrive:Obsignet", "acct-b2-free:0123456789abcdef", "acct-b2-free:0123456789abcdef.journal"}; !slices.Equal(purged, want) {
		t.Errorf("purged %v, want %v", purged, want)
	}
	rc.fail = "operations/purge"
	if err := pool.DeleteAll(t.Context(), "gdrive"); err == nil {
		t.Error("a failed purge passed")
	}
}
