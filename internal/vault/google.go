package vault

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"obsignet/internal/accounts"
	"obsignet/internal/config"
	"obsignet/internal/files"
)

// GoogleClient is the Owner's Google OAuth client (#431): a Web application
// with the drive.file scope, published, whose redirect URI is the Gateway's
// own /oauth/google. One serves any number of Google accounts.
type GoogleClient struct {
	ID, Secret                  string
	AuthURL, TokenURL, AboutURL string // Google's, unless a test stands in
}

const (
	googleAuthURL  = "https://accounts.google.com/o/oauth2/v2/auth"
	googleTokenURL = "https://oauth2.googleapis.com/token"
	googleAboutURL = "https://www.googleapis.com/drive/v3/about?fields=user(emailAddress)"
	// accountNote is the file in each Google Drive account's Obsignet
	// folder that names its account ID (#452).
	accountNote = "obsignet-account.txt"
	googleScope = "https://www.googleapis.com/auth/drive.file"
	// googleWait is how long a sign-in at Google may take.
	googleWait = 10 * time.Minute
)

var (
	// ErrAccountTaken means an account ID is in use, or once was.
	ErrAccountTaken = accounts.ErrTaken
	// ErrAccountID means an account ID doesn't follow the bucket-name rules.
	ErrAccountID = accounts.ErrBadID
)

type googleBody struct {
	ID       string `json:"id"`
	Redirect string `json:"redirect"` // the Gateway's /oauth/google, as the browser reaches it
}

type googleAnswer struct {
	URL string `json:"url"`
}

type pendingGoogle struct {
	id, redirect string
	expires      time.Time
}

// StartGoogle begins adding a Google Drive account as id, for the Owner,
// from the drive: it answers the Google sign-in URL to send the browser to.
func (vault *Vault) StartGoogle(request Request) ([]byte, error) {
	var body googleBody
	return vault.respond(request, &body, func(session opened) (any, error) {
		vault.mu.Lock()
		open := vault.current().accounts
		vault.mu.Unlock()
		redirect, err := url.Parse(body.Redirect)
		switch {
		case session.by != "":
			return nil, ErrForbidden
		case session.compartment, vault.google == nil, open == nil:
			return nil, ErrRefused
		case err != nil || redirect.Path != "/oauth/google" || redirect.Host == "" || redirect.Scheme != "https" && redirect.Hostname() != "localhost" && redirect.Hostname() != "127.0.0.1":
			return nil, ErrBadRequest
		}
		if err := open.Free(body.ID); err != nil {
			return nil, err
		}
		state := rand.Text()
		vault.mu.Lock()
		now := vault.now()
		for each, pending := range vault.googlePending {
			if now.After(pending.expires) {
				delete(vault.googlePending, each)
			}
		}
		if vault.googlePending == nil {
			vault.googlePending = map[string]pendingGoogle{}
		}
		vault.googlePending[state] = pendingGoogle{id: body.ID, redirect: body.Redirect, expires: now.Add(googleWait)}
		vault.mu.Unlock()
		query := url.Values{
			"client_id":     {vault.google.ID},
			"redirect_uri":  {body.Redirect},
			"response_type": {"code"},
			"scope":         {googleScope},
			"access_type":   {"offline"},
			"prompt":        {"consent"}, // so Google gives a refresh token each time
			"state":         {state},
		}
		return googleAnswer{URL: cmp(vault.google.AuthURL, googleAuthURL) + "?" + query.Encode()}, nil
	})
}

// FinishGoogle ends a sign-in StartGoogle began, from Google's redirect: it
// trades code for a token and adds the account. It answers the account's ID.
func (vault *Vault) FinishGoogle(ctx context.Context, state, code string) (string, error) {
	vault.mu.Lock()
	pending, ok := vault.googlePending[state]
	delete(vault.googlePending, state)
	open := vault.current().accounts
	vault.mu.Unlock()
	if !ok || vault.now().After(pending.expires) || code == "" {
		return "", errors.New("the sign-in expired or was already used")
	}
	if open == nil || vault.google == nil {
		return "", ErrLocked
	}
	token, err := vault.googleToken(ctx, pending.redirect, code)
	if err != nil {
		return "", err
	}
	vault.mu.Lock()
	unlocked, key := vault.key != nil, vault.masterKey()
	vault.mu.Unlock()
	defer key.Clear()
	if !unlocked {
		return "", ErrLocked
	}
	account := config.Account{ID: pending.id, Type: "drive", Options: map[string]string{"scope": "drive.file", "client_id": vault.google.ID}, Secrets: []string{"client_secret", "token"}}
	if err := open.Add(ctx, key, account, map[string]string{"client_secret": vault.google.Secret, "token": token}); err != nil {
		return "", err
	}
	vault.mu.Lock()
	kept := vault.current().files
	vault.mu.Unlock()
	if kept != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		go func() {
			defer cancel()
			vault.knowEmail(ctx, open, kept, pending.id)
		}()
	}
	return pending.id, nil
}

// knowEmails records which Google account each Google Drive account is,
// for those the drive's Journal doesn't name yet (#452).
func (vault *Vault) knowEmails(ctx context.Context, open *accounts.Open, kept *files.Files) {
	for _, id := range open.Google() {
		if kept.Emails()[id] == "" {
			vault.knowEmail(ctx, open, kept, id)
		}
	}
}

// knowEmail asks Google which account id signs in as, records it in the
// drive's Journal, and names id in a note in that account's Obsignet
// folder, so either tells them apart without the Gateway. A failure is
// logged, to try again at the next Unlock.
func (vault *Vault) knowEmail(ctx context.Context, open *accounts.Open, kept *files.Files, id string) {
	secrets, err := open.Secrets(id)
	var email string
	if err == nil {
		email, err = vault.googleEmail(ctx, secrets["token"])
	}
	if err == nil {
		err = kept.SetEmail(ctx, id, email)
	}
	if err == nil {
		note := fmt.Sprintf("obsignet-account: %s\ngoogle-account: %s\n\nThis folder holds Obsignet's encrypted files for its Storage Account %s. Nothing here can be read without the drive's Recovery Phrase.\n", id, email, id)
		err = open.Note(ctx, id, accountNote, []byte(note))
	}
	if err != nil {
		log.Printf("Storage Account %s: finding its Google account: %v", id, err)
	}
}

// googleEmail is the Google account a token, as rclone keeps it, signs in
// as: refreshed first if it has expired.
func (vault *Vault) googleEmail(ctx context.Context, token string) (string, error) {
	var kept struct {
		AccessToken  string    `json:"access_token"`
		RefreshToken string    `json:"refresh_token"`
		Expiry       time.Time `json:"expiry"`
	}
	if err := json.Unmarshal([]byte(token), &kept); err != nil {
		return "", fmt.Errorf("reading its token: %w", err)
	}
	access := kept.AccessToken
	if !kept.Expiry.After(vault.now().Add(time.Minute)) {
		var err error
		if access, err = vault.refreshGoogle(ctx, kept.RefreshToken); err != nil {
			return "", err
		}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, cmp(vault.google.AboutURL, googleAboutURL), nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("Authorization", "Bearer "+access)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	var about struct {
		User struct {
			EmailAddress string `json:"emailAddress"`
		} `json:"user"`
	}
	if err := json.NewDecoder(response.Body).Decode(&about); err != nil || response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("asking Google: %s, %v", response.Status, err)
	}
	if about.User.EmailAddress == "" {
		return "", errors.New("asking Google: no email address")
	}
	return about.User.EmailAddress, nil
}

// refreshGoogle trades a refresh token for an access token.
func (vault *Vault) refreshGoogle(ctx context.Context, refresh string) (string, error) {
	form := url.Values{"refresh_token": {refresh}, "client_id": {vault.google.ID}, "client_secret": {vault.google.Secret}, "grant_type": {"refresh_token"}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, cmp(vault.google.TokenURL, googleTokenURL), strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	var answer struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil || answer.AccessToken == "" {
		return "", fmt.Errorf("refreshing its token: %s %v", answer.Error, err)
	}
	return answer.AccessToken, nil
}

// googleToken trades an authorization code for a token, as rclone keeps it.
func (vault *Vault) googleToken(ctx context.Context, redirect, code string) (string, error) {
	form := url.Values{
		"code":          {code},
		"client_id":     {vault.google.ID},
		"client_secret": {vault.google.Secret},
		"redirect_uri":  {redirect},
		"grant_type":    {"authorization_code"},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, cmp(vault.google.TokenURL, googleTokenURL), strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", fmt.Errorf("signing in to Google: %w", err)
	}
	defer response.Body.Close()
	var answer struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		TokenType    string `json:"token_type"`
		Error        string `json:"error"`
		Description  string `json:"error_description"`
	}
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		return "", fmt.Errorf("signing in to Google: %w", err)
	}
	switch {
	case answer.Error != "":
		return "", fmt.Errorf("signing in to Google: %s %s", answer.Error, answer.Description)
	case answer.RefreshToken == "" || answer.AccessToken == "":
		return "", errors.New("signing in to Google: no refresh token given")
	}
	token, err := json.Marshal(map[string]string{
		"access_token":  answer.AccessToken,
		"token_type":    answer.TokenType,
		"refresh_token": answer.RefreshToken,
		"expiry":        vault.now().Add(time.Duration(answer.ExpiresIn) * time.Second).Format(time.RFC3339Nano),
	})
	return string(token), err
}

func cmp(value, otherwise string) string {
	if value != "" {
		return value
	}
	return otherwise
}
