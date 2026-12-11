package forksync

import "testing"

func TestParseGitHubRemote(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    RepoSlug
		wantErr bool
	}{
		{
			name: "SSH_SCP_WithGitSuffix",
			raw:  "git@github.com:example-org/sample-repo.git",
			want: RepoSlug{Host: "github.com", Owner: "example-org", Name: "sample-repo"},
		},
		{
			name: "SSH_SCP_NoGitSuffix",
			raw:  "git@github.com:example-user/sample-repo",
			want: RepoSlug{Host: "github.com", Owner: "example-user", Name: "sample-repo"},
		},
		{
			name: "SSH_Scheme_WithPort",
			raw:  "ssh://git@github.example.com:2222/Org-Name/Repo_One.git",
			want: RepoSlug{Host: "github.example.com", Owner: "Org-Name", Name: "Repo_One"},
		},
		{
			name: "HTTPS_WithGitSuffix",
			raw:  "https://github.com/example-org/sample-repo.git",
			want: RepoSlug{Host: "github.com", Owner: "example-org", Name: "sample-repo"},
		},
		{
			name: "HTTPS_TrailingSlashAndWhitespace",
			raw:  "  https://GITHUB.COM/example-org/sample-repo/  ",
			want: RepoSlug{Host: "github.com", Owner: "example-org", Name: "sample-repo"},
		},
		{
			name: "GitScheme",
			raw:  "git://github.com/example-org/sample-repo.git",
			want: RepoSlug{Host: "github.com", Owner: "example-org", Name: "sample-repo"},
		},
		{
			name:    "Empty",
			raw:     "",
			wantErr: true,
		},
		{
			name:    "LocalAbsolutePath",
			raw:     "/tmp/repos/sample.git",
			wantErr: true,
		},
		{
			name:    "LocalRelativePath",
			raw:     "./sample.git",
			wantErr: true,
		},
		{
			name:    "FileScheme",
			raw:     "file:///tmp/repos/sample.git",
			wantErr: true,
		},
		{
			name:    "ThreePathSegments",
			raw:     "https://gitlab.example.com/group/subgroup/repo.git",
			wantErr: true,
		},
		{
			name:    "SinglePathSegment",
			raw:     "https://github.com/only-owner",
			wantErr: true,
		},
		{
			name:    "UnsupportedScheme",
			raw:     "ftp://github.com/owner/repo.git",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseGitHubRemote(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseGitHubRemote(%q) = %+v, want error", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseGitHubRemote(%q) unexpected error: %v", tc.raw, err)
			}
			if got != tc.want {
				t.Errorf("ParseGitHubRemote(%q) = %+v, want %+v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestRepoSlug_EqualCaseInsensitive(t *testing.T) {
	a := RepoSlug{Host: "github.com", Owner: "ExampleOrg", Name: "Project"}
	b := RepoSlug{Host: "GITHUB.COM", Owner: "exampleorg", Name: "project"}
	c := RepoSlug{Host: "github.com", Owner: "other", Name: "Project"}

	if !a.Equal(b) {
		t.Errorf("expected %+v to equal %+v", a, b)
	}
	if a.Equal(c) {
		t.Errorf("expected %+v not to equal %+v", a, c)
	}
}

func TestEscapeBranchRefPath(t *testing.T) {
	tests := []struct {
		branch string
		want   string
	}{
		{"main", "main"},
		{"docs/root-agents-md", "docs/root-agents-md"},
		{"feat/101-a b#1+2", "feat/101-a%20b%231+2"},
	}
	for _, tc := range tests {
		if got := EscapeBranchRefPath(tc.branch); got != tc.want {
			t.Errorf("EscapeBranchRefPath(%q) = %q, want %q", tc.branch, got, tc.want)
		}
	}
}
