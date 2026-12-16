// Package oidcsetup validates host-provisioned OpenID Connect discovery.
// It does not authenticate users or issue sessions.
package oidcsetup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const maxMetadataBytes = 256 << 10

// Config is host-provisioned, never supplied by a discovery API caller.
// There is deliberately no client secret in this discovery-only stage.
type Config struct {
	Issuer   string `json:"issuer"`
	ClientID string `json:"client_id"`
}

// Validate checks the issuer URL before any network request is made.
func (c Config) Validate() error {
	if c.Issuer == "" {
		return errors.New("OIDC issuer is not configured")
	}
	u, err := httpsURL(c.Issuer)
	if err != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(c.Issuer, "#") {
		return errors.New("issuer must be an absolute HTTPS URL without user info, query or fragment")
	}
	return nil
}

func httpsURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.Contains(raw, "#") || u.Opaque != "" {
		return nil, errors.New("expected an absolute HTTPS URL without user info or fragment")
	}
	return u, nil
}

// Metadata contains only public provider information; no credential is sent.
type Metadata struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	PKCES256              bool   `json:"pkce_s256_advertised"`
}

type discoveryDocument struct {
	Metadata
	ResponseTypes     []string `json:"response_types_supported"`
	SigningAlgorithms []string `json:"id_token_signing_alg_values_supported"`
	ChallengeMethods  []string `json:"code_challenge_methods_supported"`
}

// Discover fetches only the configured issuer's metadata. Redirects are
// refused; discovered endpoints are validated but never contacted here.
func Discover(ctx context.Context, c Config) (Metadata, error) {
	return discover(ctx, c, nil)
}

func discover(ctx context.Context, c Config, transport http.RoundTripper) (Metadata, error) {
	if err := c.Validate(); err != nil {
		return Metadata{}, err
	}
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.Issuer, "/")+"/.well-known/openid-configuration", nil)
	if err != nil {
		return Metadata{}, errors.New("could not construct provider discovery request")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return Metadata{}, errors.New("provider discovery request failed (check network, DNS and TLS trust)")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return Metadata{}, fmt.Errorf("provider discovery returned HTTP %d", resp.StatusCode)
	}
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return Metadata{}, errors.New("provider discovery did not return JSON")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataBytes+1))
	if err != nil || len(body) > maxMetadataBytes {
		return Metadata{}, errors.New("provider discovery response could not be read or exceeds the size limit")
	}
	var doc discoveryDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		return Metadata{}, errors.New("invalid provider discovery JSON")
	}
	if doc.Issuer != c.Issuer {
		return Metadata{}, errors.New("provider issuer does not exactly match the configured issuer")
	}
	for _, endpoint := range []string{doc.AuthorizationEndpoint, doc.TokenEndpoint, doc.JWKSURI} {
		if _, err := httpsURL(endpoint); err != nil {
			return Metadata{}, errors.New("provider metadata is missing a required HTTPS endpoint")
		}
	}
	if !slices.Contains(doc.ResponseTypes, "code") {
		return Metadata{}, errors.New("provider does not advertise authorization code flow")
	}
	if !slices.Contains(doc.SigningAlgorithms, "RS256") {
		return Metadata{}, errors.New("provider does not advertise RS256 ID token signing")
	}
	doc.PKCES256 = slices.Contains(doc.ChallengeMethods, "S256")
	return doc.Metadata, nil
}
