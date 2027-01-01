package gateway

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"

	"obsignet/internal/auth"
	"obsignet/internal/vault"
)

var statuses = []struct {
	status int
	errs   []error
}{
	{http.StatusLocked, []error{vault.ErrLocked, vault.ErrSecureClosed}},
	{http.StatusUnauthorized, []error{vault.ErrNoSession}},
	{http.StatusPreconditionRequired, []error{vault.ErrNeedsSecure}},
	{http.StatusForbidden, []error{vault.ErrForbidden}},
	{http.StatusServiceUnavailable, []error{vault.ErrNotReady, vault.ErrNotInitialised, vault.ErrNoUnlockKey}},
	{http.StatusNotFound, []error{vault.ErrNotFound, vault.ErrNoUpload}},
	{http.StatusBadRequest, []error{vault.ErrBadRequest, vault.ErrInvalidName, vault.ErrMalformedPhrase, vault.ErrAccountID}},
	{http.StatusConflict, []error{vault.ErrConflict, vault.ErrOffset, vault.ErrRefused, vault.ErrJournalAccount, vault.ErrJournalStayed, vault.ErrAccountTaken, vault.ErrNoKeyB, vault.ErrNoKeyC, vault.ErrNeedsKeyB, vault.ErrAlreadyUnlocked}},
	{http.StatusUnprocessableEntity, []error{vault.ErrWrongPhrase}},
	{http.StatusRequestEntityTooLarge, []error{vault.ErrTooLong}},
	{http.StatusInsufficientStorage, []error{vault.ErrFull}},
	{http.StatusRequestedRangeNotSatisfiable, []error{vault.ErrRange}},
	{http.StatusGone, []error{vault.ErrContentMissing}},
}

// statusOf is the status for a Vault error: 502 for any it doesn't know,
// which come from the Storage Backend or an account.
func statusOf(err error) int {
	for _, entry := range statuses {
		for _, known := range entry.errs {
			if errors.Is(err, known) {
				return entry.status
			}
		}
	}
	return http.StatusBadGateway
}

// fail answers r with the status for a Vault error. A 5xx is logged, and
// only the Owner and the control socket see its text: backend errors can
// name accounts and buckets (#202).
func fail(w http.ResponseWriter, r *http.Request, err error) {
	status := statusOf(err)
	var tooMany *vault.TooManyAttempts
	switch {
	case errors.As(err, &tooMany):
		w.Header().Set("Retry-After", strconv.Itoa(int(tooMany.Wait.Seconds())+1))
		status = http.StatusTooManyRequests
	case errors.Is(err, vault.ErrNotReady):
		w.Header().Set("Retry-After", notReadyRetry)
	}
	if status >= 500 {
		log.Printf("gateway: %d %s: %v", status, r.Pattern, err)
		if !auth.IsOwner(r) && !fromControl(r) {
			http.Error(w, http.StatusText(status), status)
			return
		}
	}
	http.Error(w, err.Error(), status)
}

type controlKey struct{}

func markControl(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), controlKey{}, true)))
	})
}

func fromControl(r *http.Request) bool {
	control, _ := r.Context().Value(controlKey{}).(bool)
	return control
}
