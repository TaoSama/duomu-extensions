package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func fakeHookCLI(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	const script = `#!/bin/sh
for arg do
 case "$arg" in
 --slurp) echo 'unknown flag: --slurp' >&2; exit 1 ;;
 --paginate) paginate=yes ;;
 esac
done
if [ "$paginate" != yes ]; then echo 'missing pagination' >&2; exit 1; fi
if [ -n "$DIAGNOSTIC" ]; then
 printf '%s\n' "$DIAGNOSTIC" >&2
 exit 1
fi
printf '%s' "$PAGES"
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("DIAGNOSTIC", "")
}

func TestGitHubHookAPIPages(t *testing.T) {
	fakeHookCLI(t)
	for _, tc := range []struct {
		name, output string
		ids          []int64
		invalid      bool
	}{
		{"single", `[{"id":1}]`, []int64{1}, false},
		{"multiple", "[{\"id\":1}][]\n[{\"id\":2},{\"id\":3}]\n", []int64{1, 2, 3}, false},
		{"empty", "[]", nil, false},
		{"truncated", `[{"id":1}][`, nil, true},
		{"null", "null", nil, true},
		{"missing", "", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PAGES", tc.output)
			var pages [][]githubListedHook
			err := githubHookAPI(t.Context(), "GET", "repos/org/repo/hooks", nil, &pages)
			if (err != nil) != tc.invalid {
				t.Fatalf("unexpected result: %v", err)
			}
			var ids []int64
			for _, page := range pages {
				for _, hook := range page {
					ids = append(ids, hook.ID)
				}
			}
			if !slices.Equal(ids, tc.ids) {
				t.Fatalf("got IDs %v, want %v", ids, tc.ids)
			}
		})
	}
}

func TestGitHubHookAPIDiagnostics(t *testing.T) {
	fakeHookCLI(t)
	for _, tc := range []struct{ stderr, want string }{
		{"unknown flag: --slurp", "请升级 GitHub CLI（unknown flag: --slurp）"},
		{"gh: Bad Gateway (HTTP 502)", "GitHub 请求失败（HTTP 502）"},
		{"connection refused", "请检查 GitHub 网络连接（connection refused）"},
		{"gh: Forbidden (HTTP 403)", "请检查仓库和 webhook 权限（HTTP 403）"},
		{"API rate limit exceeded (HTTP 403)", "GitHub 请求过多，请稍后重试（API rate limit exceeded）"},
		{"unrecognized ghp_private", "GitHub webhook 同步失败，请重试（gh exit status 1）"},
	} {
		t.Setenv("DIAGNOSTIC", tc.stderr+"\ngh api --input - repos/private/hooks\nAuthorization: Bearer ghp_private")
		var pages [][]githubListedHook
		err := githubHookAPI(t.Context(), "GET", "repos/private/hooks", nil, &pages)
		if err == nil || err.Error() != tc.want {
			t.Fatalf("got %v, want %q", err, tc.want)
		}
	}
}
