package archtest

import (
	"os/exec"
	"strings"
	"testing"
)

var adapters = []string{
	"internal/storage/telegram",
	"internal/storage/rclone",
	"internal/storage/r2",
	"internal/storage/s3",
	"internal/auth/cloudflare",
	"internal/auth/local",
}

var core = []string{
	"internal/vault",
	"internal/gateway",
	"internal/files",
	"internal/drive",
	"internal/compartment",
}

var serviceSDKs = []string{"github.com/gotd/", "github.com/minio/"}

func goList(t *testing.T, args ...string) []string {
	t.Helper()
	out, err := exec.Command("go", append([]string{"list"}, args...)...).Output()
	if err != nil {
		t.Fatalf("go list %v: %v", args, err)
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

func module(t *testing.T) string {
	t.Helper()
	return goList(t, "-m")[0]
}

func isAdapter(path string) bool {
	for _, adapter := range adapters {
		if path == adapter {
			return true
		}
	}
	return false
}

func TestAdaptersStayBehindTheirPorts(t *testing.T) {
	sources(t)
	mod := module(t)
	for _, line := range goList(t, "-f", "{{.ImportPath}}|{{join .Imports \" \"}} {{join .TestImports \" \"}} {{join .XTestImports \" \"}}", mod+"/...") {
		pkg, imports, _ := strings.Cut(line, "|")
		pkg = strings.TrimPrefix(pkg, mod+"/")
		if strings.HasPrefix(pkg, "cmd/") || isAdapter(pkg) {
			continue
		}
		for _, imported := range strings.Fields(imports) {
			if adapter := strings.TrimPrefix(imported, mod+"/"); isAdapter(adapter) {
				t.Errorf("%s imports %s. Only cmd/* and other adapters may: depend on the port the adapter implements, and pass the adapter in from cmd/obsignet/main.go.", pkg, adapter)
			}
		}
	}
}

func TestCoreLinksNoServiceSDK(t *testing.T) {
	sources(t)
	mod := module(t)
	for _, pkg := range core {
		deps := goList(t, "-deps", mod+"/"+pkg)
		for _, sdk := range serviceSDKs {
			var linked []string
			for _, dep := range deps {
				if strings.HasPrefix(dep, sdk) {
					linked = append(linked, dep)
				}
			}
			if len(linked) > 0 {
				t.Errorf("%s links %d packages of %s, such as %s. A service's SDK belongs in its adapter alone: find the import that pulls it in (go mod why %s) and put a port in front of it.", pkg, len(linked), sdk, linked[0], linked[0])
			}
		}
	}
}
