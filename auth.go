package main

// Portions ported from https://github.com/arkenoi/timeline-export (MIT; see LICENSE.timeline-export).

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

const maxLoginAnswerSize = 1 << 20

var oauthEndpoint = testEndpoint("GMAPS_TIMELINE_OAUTH_URL", "https://android.clients.google.com/auth")
var oauthHTTPClient = func() *http.Client {
	return &http.Client{Transport: &http.Transport{
		ForceAttemptHTTP2: false,
		TLSClientConfig:   &tls.Config{NextProtos: []string{"http/1.1"}},
	}}
}

type credentials struct {
	Email       string `json:"email"`
	AndroidID   string `json:"android_id"`
	MasterToken string `json:"master_token"`
	Key         string `json:"key"`
}

func readCredentials(path string) (credentials, []byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return credentials{}, nil, fmt.Errorf("cannot read credentials")
	}
	var value credentials
	if err := json.Unmarshal(data, &value); err != nil {
		return credentials{}, nil, fmt.Errorf("credentials are not valid JSON")
	}
	if value.Email == "" || value.AndroidID == "" || value.MasterToken == "" || value.Key == "" {
		return credentials{}, nil, fmt.Errorf("credentials must contain email, android_id, master_token, and key")
	}
	key, err := base64.StdEncoding.DecodeString(value.Key)
	if err != nil {
		key, err = base64.RawStdEncoding.DecodeString(value.Key)
	}
	if err != nil || len(key) != 32 {
		return credentials{}, nil, fmt.Errorf("credentials key must be base64 of 32 bytes")
	}
	return value, key, nil
}

func oauthToken(ctx context.Context, creds credentials) (string, error) {
	form := url.Values{
		"accountType":                  {"HOSTED_OR_GOOGLE"},
		"Email":                        {creds.Email},
		"has_permission":               {"1"},
		"EncryptedPasswd":              {creds.MasterToken},
		"service":                      {"oauth2:https://www.googleapis.com/auth/webhistory"},
		"source":                       {"android"},
		"androidId":                    {creds.AndroidID},
		"app":                          {"com.google.android.gms"},
		"client_sig":                   {"38918a453d07199354f8b19af05ec6562ced5788"},
		"device_country":               {"us"},
		"operatorCountry":              {"us"},
		"lang":                         {"en"},
		"sdk_version":                  {"17"},
		"google_play_services_version": {"240913000"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, oauthEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("cannot make login request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "GoogleAuth/1.4")
	response, err := oauthHTTPClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("login request failed")
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxLoginAnswerSize+1))
	if err != nil {
		return "", fmt.Errorf("cannot read login response")
	}
	if len(body) > maxLoginAnswerSize {
		return "", fmt.Errorf("login response is larger than 1 MiB")
	}
	values := map[string]string{}
	for _, line := range strings.Split(string(body), "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if found {
			values[key] = value
		}
	}
	if values["Error"] != "" {
		return "", fmt.Errorf("Google login failed: a new login is necessary, see the README")
	}
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("login failed with HTTP status %d", response.StatusCode)
	}
	if response.ProtoMajor != 1 || response.ProtoMinor != 1 {
		return "", fmt.Errorf("login did not use HTTP/1.1")
	}
	if values["Auth"] == "" {
		return "", fmt.Errorf("Google login returned no token: a new login is necessary, see the README")
	}
	return values["Auth"], nil
}
