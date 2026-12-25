// Package gitlab is the small part of the GitLab REST API devkit needs:
// who the token belongs to, and the projects of a group (subgroups
// included) the token can see.
package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	Host  string // https://gitlab.example.com
	Token string
	HTTP  *http.Client
}

func isLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func checkTransportScheme(u *url.URL) error {
	if u == nil || u.Hostname() == "" {
		return errors.New("gitlab: missing host")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if isLoopbackHost(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("gitlab: refusing to send token over insecure http:// to %s (use https://)", u.Host)
	default:
		return fmt.Errorf("gitlab: unsupported URL scheme %q", u.Scheme)
	}
}

func checkSameHostRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("gitlab: stopped after 10 redirects")
	}
	if err := checkTransportScheme(req.URL); err != nil {
		req.Header.Del("PRIVATE-TOKEN")
		req.Header.Del("Authorization")
		return err
	}
	if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
		req.Header.Del("PRIVATE-TOKEN")
		req.Header.Del("Authorization")
		return fmt.Errorf("gitlab: refusing cross-host redirect from %s to %s", via[0].URL.Host, req.URL.Host)
	}
	return nil
}

func New(host, token string) *Client {
	return &Client{
		Host:  strings.TrimRight(host, "/"),
		Token: token,
		HTTP: &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: checkSameHostRedirect,
		},
	}
}

type User struct {
	Username string `json:"username"`
	Name     string `json:"name"`
}

// Project is one repository.
type Project struct {
	ID                int    `json:"id"`
	Path              string `json:"path"`                // ser-member
	PathWithNamespace string `json:"path_with_namespace"` // sportsbook/backend/ser-member
	HTTPURL           string `json:"http_url_to_repo"`
	DefaultBranch     string `json:"default_branch"`
	Archived          bool   `json:"archived"`
	EmptyRepo         bool   `json:"empty_repo"`
}

func (c *Client) get(ctx context.Context, path string, q url.Values, v any) (http.Header, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	base, err := url.Parse(c.Host)
	if err != nil {
		return nil, fmt.Errorf("gitlab: invalid host %q: %w", c.Host, err)
	}
	if err := checkTransportScheme(base); err != nil {
		return nil, err
	}
	u := c.Host + "/api/v4" + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("PRIVATE-TOKEN", c.Token)
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second, CheckRedirect: checkSameHostRedirect}
	} else if httpClient.CheckRedirect == nil {
		cp := *httpClient
		cp.CheckRedirect = checkSameHostRedirect
		httpClient = &cp
	}
	res, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if res.StatusCode == 401 {
		return nil, fmt.Errorf("%s: the token was refused (401): run devkit auth %s again", c.Host, c.Host)
	}
	if res.StatusCode/100 != 2 {
		return nil, fmt.Errorf("GET %s: %s: %s", u, res.Status, strings.TrimSpace(string(body)))
	}
	return res.Header, json.Unmarshal(body, v)
}

// User is the owner of the token.
func (c *Client) User(ctx context.Context) (*User, error) {
	var u User
	if _, err := c.get(ctx, "/user", nil, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

// GroupProjects lists every project under group (a path such as
// "sportsbook"), subgroups included, that the token can see.
func (c *Client) GroupProjects(ctx context.Context, group string) ([]Project, error) {
	var all []Project
	for page := 1; ; page++ {
		q := url.Values{"include_subgroups": {"true"}, "per_page": {"100"}, "page": {strconv.Itoa(page)}, "simple": {"false"}, "order_by": {"path"}, "sort": {"asc"}}
		var batch []Project
		h, err := c.get(ctx, "/groups/"+url.PathEscape(group)+"/projects", q, &batch)
		if err != nil {
			return nil, err
		}
		all = append(all, batch...)
		if next := h.Get("X-Next-Page"); next == "" || len(batch) == 0 {
			break
		}
	}
	return all, nil
}
