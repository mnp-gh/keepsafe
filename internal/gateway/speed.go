package gateway

import (
	"net/http"

	"obsignet/internal/vault"
)

// SpeedTests is what the speed test routes need of the Vault (#615).
type SpeedTests interface {
	TestSpeed(request vault.Request, account string) ([]byte, error)
}

func speedRoutes(handle func(string, http.HandlerFunc), v SpeedTests) {
	handle("POST /accounts/{account}/speed-test", sealed(func(r *http.Request, q vault.Request) ([]byte, error) {
		return v.TestSpeed(q, r.PathValue("account"))
	}))
	handle("POST /backend/speed-test", sealed(func(_ *http.Request, q vault.Request) ([]byte, error) {
		return v.TestSpeed(q, "")
	}))
}

func speedStatus(each map[string]any, status vault.Status, account string) {
	if rate, ok := status.Speeds[account]; ok {
		each["speed"] = map[string]any{"down": rate.Down, "up": rate.Up}
	}
	if test, ok := status.SpeedTests[account]; ok {
		shown := map[string]any{"running": test.Running, "down": test.Rate.Down, "up": test.Rate.Up}
		if test.Err != "" {
			shown["error"] = test.Err
		}
		each["speed_test"] = shown
	}
}
