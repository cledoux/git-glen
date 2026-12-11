// Package forksync implements PR-backed synchronization and post-merge cleanup
// for GitHub fork-based and single-remote repositories.
package forksync

import (
	"fmt"
	"net/url"
	"strings"
)

// RepoSlug identifies a GitHub repository by host, owner, and repository name.
type RepoSlug struct {
	Host  string
	Owner string
	Name  string
}

// FullName returns "<owner>/<name>".
func (r RepoSlug) FullName() string {
	return r.Owner + "/" + r.Name
}

// Equal reports whether two repository slugs refer to the same repository
// (case-insensitive on host, owner, and name).
func (r RepoSlug) Equal(other RepoSlug) bool {
	return strings.EqualFold(r.Host, other.Host) &&
		strings.EqualFold(r.Owner, other.Owner) &&
		strings.EqualFold(r.Name, other.Name)
}

// IsGitHubDotCom reports whether the repository is hosted on github.com.
func (r RepoSlug) IsGitHubDotCom() bool {
	return strings.EqualFold(r.Host, "github.com")
}

// ParseGitHubRemote parses an SSH or HTTPS Git remote URL into a RepoSlug.
// Supported forms:
//   - git@github.com:owner/repo(.git)
//   - ssh://git@github.com[:port]/owner/repo(.git)
//   - https://github.com/owner/repo(.git)
//   - http://github.com/owner/repo(.git)
//   - git://github.com/owner/repo(.git)
func ParseGitHubRemote(rawURL string) (RepoSlug, error) {
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return RepoSlug{}, fmt.Errorf("empty remote URL")
	}

	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "./") || strings.HasPrefix(raw, "../") || strings.HasPrefix(raw, "file://") {
		return RepoSlug{}, fmt.Errorf("unsupported local remote URL %q: expected a GitHub SSH or HTTPS URL", rawURL)
	}

	var host, pathPart string

	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return RepoSlug{}, fmt.Errorf("invalid remote URL %q: %w", rawURL, err)
		}
		switch strings.ToLower(u.Scheme) {
		case "https", "http", "ssh", "git":
		default:
			return RepoSlug{}, fmt.Errorf("unsupported remote URL scheme %q in %q", u.Scheme, rawURL)
		}
		host = u.Hostname()
		pathPart = u.Path
	} else if colonIdx := strings.IndexByte(raw, ':'); colonIdx > 0 {
		// SCP-like SSH syntax: [user@]host:owner/repo(.git)
		hostPart := raw[:colonIdx]
		if atIdx := strings.LastIndexByte(hostPart, '@'); atIdx >= 0 {
			hostPart = hostPart[atIdx+1:]
		}
		if strings.ContainsAny(hostPart, "/\\ ") {
			return RepoSlug{}, fmt.Errorf("unsupported remote URL %q: expected a GitHub SSH or HTTPS URL", rawURL)
		}
		host = hostPart
		pathPart = raw[colonIdx+1:]
	} else {
		return RepoSlug{}, fmt.Errorf("unsupported remote URL %q: expected a GitHub SSH or HTTPS URL", rawURL)
	}

	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return RepoSlug{}, fmt.Errorf("missing host in remote URL %q", rawURL)
	}

	cleanPath := strings.Trim(pathPart, "/")
	cleanPath = strings.TrimSuffix(cleanPath, ".git")
	cleanPath = strings.Trim(cleanPath, "/")

	segments := strings.Split(cleanPath, "/")
	if len(segments) != 2 || segments[0] == "" || segments[1] == "" {
		return RepoSlug{}, fmt.Errorf("unsupported repository path %q in remote URL %q: expected <owner>/<repo>", cleanPath, rawURL)
	}

	return RepoSlug{
		Host:  host,
		Owner: segments[0],
		Name:  segments[1],
	}, nil
}

// EscapeBranchRefPath percent-escapes each slash-delimited segment of a branch
// name for GitHub REST endpoints (such as git/refs/heads/<branch>) while
// preserving '/' separators.
func EscapeBranchRefPath(branch string) string {
	parts := strings.Split(branch, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}
