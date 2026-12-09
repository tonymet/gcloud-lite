package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tonymet/gcloud-go/github"
	"github.com/tonymet/gcloud-go/misc"
)

func Test_incrementVersion(t *testing.T) {
	tests := []struct {
		name      string
		v         string
		want      string
		wantPanic bool
	}{
		{name: "test1", v: "474.0.0", want: "475.0.0"},
		{name: "zero major", v: "0.0.0", want: "1.0.0"},
		{name: "drops minor and patch", v: "474.1.2", want: "475.0.0"},
		{name: "invalid version panics", v: "abc", wantPanic: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.wantPanic {
				defer func() {
					if r := recover(); r == nil {
						t.Errorf("IncrementVersion(%q) expected panic", tt.v)
					}
				}()
			}
			if got := misc.IncrementVersion(tt.v); got != tt.want {
				t.Errorf("IncrementVersion() = %v, want %v", got, tt.want)
			}
		})
	}
}

func newMockGCSServer(t *testing.T, objects map[string]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			key := strings.TrimPrefix(r.URL.Path, "/")
			val, ok := objects[key]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(val))
		case http.MethodPost:
			// Handle multipart upload: /upload/storage/v1/b/<bucket>/o
			const prefix = "/upload/storage/v1/b/"
			if !strings.HasPrefix(r.URL.Path, prefix) {
				http.NotFound(w, r)
				return
			}
			rest := strings.TrimPrefix(r.URL.Path, prefix)
			bucket := strings.TrimSuffix(rest, "/o")
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			name := r.URL.Query().Get("name")
			if name == "" {
				// Parse object name from multipart metadata part if present.
				if idx := bytes.Index(body, []byte(`"name":"`)); idx >= 0 {
					start := idx + len(`"name":"`)
					if end := bytes.IndexByte(body[start:], '"'); end >= 0 {
						name = string(body[start : start+end])
					}
				}
			}
			objects[bucket+"/"+name] = string(body)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"bucket": bucket,
				"name":   name,
			})
		default:
			http.NotFound(w, r)
		}
	}))
}

func Test_getObjectContents(t *testing.T) {
	tests := []struct {
		name      string
		bucket    string
		object    string
		objects   map[string]string
		want      string
		wantPanic bool
	}{
		{
			name:    "test1",
			bucket:  "tonym.us",
			object:  "gcloud-lite/test-version-saved",
			objects: map[string]string{"tonym.us/gcloud-lite/test-version-saved": "486.0.0"},
			want:    "486.0.0",
		},
		{
			name:      "missing object panics",
			bucket:    "tonym.us",
			object:    "gcloud-lite/missing",
			objects:   map[string]string{},
			wantPanic: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newMockGCSServer(t, tt.objects)
			defer srv.Close()
			t.Setenv("STORAGE_EMULATOR_HOST", srv.URL)

			if tt.wantPanic {
				defer func() {
					if r := recover(); r == nil {
						t.Errorf("GetObjectContents() expected panic")
					}
				}()
			}

			if got := misc.GetObjectContents(tt.bucket, tt.object); got != tt.want {
				t.Errorf("GetObjectContents() = %v, want %v", got, tt.want)
			}
		})
	}
}

func Test_getActiveVersion(t *testing.T) {
	objects := map[string]string{
		"tonym.us/gcloud-lite/test-version-saved": "486.0.0",
	}
	srv := newMockGCSServer(t, objects)
	defer srv.Close()
	t.Setenv("STORAGE_EMULATOR_HOST", srv.URL)

	if got := misc.GetActiveVersion("tonym.us", "gcloud-lite/test-version-saved"); got != "487.0.0" {
		t.Errorf("GetActiveVersion() = %v, want 487.0.0", got)
	}
}

func Test_setObject(t *testing.T) {
	objects := map[string]string{}
	srv := newMockGCSServer(t, objects)
	defer srv.Close()
	t.Setenv("STORAGE_EMULATOR_HOST", srv.URL)

	if err := misc.SetObject("tonym.us", "gcloud-lite/version", "487.0.0"); err != nil {
		t.Fatalf("SetObject() unexpected error: %v", err)
	}
	got, ok := objects["tonym.us/gcloud-lite/version"]
	if !ok {
		t.Fatalf("expected object to be uploaded to mock GCS")
	}
	if !strings.Contains(got, "487.0.0") {
		t.Errorf("uploaded payload %q does not contain expected contents %q", got, "487.0.0")
	}
}

func Test_run_subcommands(t *testing.T) {
	t.Run("missing subcommand", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := run(nil, &stdout, &stderr, cliDeps{})
		if err == nil {
			t.Fatal("expected error for missing subcommand")
		}
	})

	t.Run("invalid subcommand", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := run([]string{"unknown-cmd"}, &stdout, &stderr, cliDeps{})
		if err == nil {
			t.Fatal("expected error for invalid subcommand")
		}
	})

	t.Run("set-object", func(t *testing.T) {
		var gotBucket, gotObj, gotVal string
		deps := cliDeps{
			setObject: func(b, o, v string) error {
				gotBucket, gotObj, gotVal = b, o, v
				return nil
			},
		}
		var stdout, stderr bytes.Buffer
		if err := run([]string{"set-object", "bkt", "obj", "488.0.0"}, &stdout, &stderr, deps); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if gotBucket != "bkt" || gotObj != "obj" || gotVal != "488.0.0" {
			t.Errorf("got (%q, %q, %q), want (bkt, obj, 488.0.0)", gotBucket, gotObj, gotVal)
		}
	})

	t.Run("sync-down", func(t *testing.T) {
		var gotBucket, gotPrefix string
		deps := cliDeps{
			syncDown: func(b, p string) {
				gotBucket, gotPrefix = b, p
			},
		}
		var stdout, stderr bytes.Buffer
		if err := run([]string{"sync-down", "bkt", "prefix/"}, &stdout, &stderr, deps); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if gotBucket != "bkt" || gotPrefix != "prefix/" {
			t.Errorf("got (%q, %q), want (bkt, prefix/)", gotBucket, gotPrefix)
		}
	})

	t.Run("active-version", func(t *testing.T) {
		deps := cliDeps{
			getActiveVersion: func(b, o string) string {
				if b != "bkt" || o != "obj" {
					t.Errorf("unexpected args (%q, %q)", b, o)
				}
				return "489.0.0"
			},
		}
		var stdout, stderr bytes.Buffer
		if err := run([]string{"active-version", "bkt", "obj"}, &stdout, &stderr, deps); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if stdout.String() != "489.0.0\n" {
			t.Errorf("stdout = %q, want %q", stdout.String(), "489.0.0\n")
		}
	})

	t.Run("get-object", func(t *testing.T) {
		var gotBucket, gotObj string
		deps := cliDeps{
			getObjectStdout: func(b, o string) {
				gotBucket, gotObj = b, o
			},
		}
		var stdout, stderr bytes.Buffer
		if err := run([]string{"get-object", "bkt", "obj"}, &stdout, &stderr, deps); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if gotBucket != "bkt" || gotObj != "obj" {
			t.Errorf("got (%q, %q), want (bkt, obj)", gotBucket, gotObj)
		}
	})

	t.Run("pub-sub-build", func(t *testing.T) {
		var gotProject, gotTopic string
		var gotObj any
		deps := cliDeps{
			pubSubPush: func(p, top string, obj any) error {
				gotProject, gotTopic, gotObj = p, top, obj
				return nil
			},
		}
		var stdout, stderr bytes.Buffer
		if err := run([]string{"pub-sub-build", "tonym-us", "build-topic", "490.0.0"}, &stdout, &stderr, deps); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantBC := misc.BuildCommand{Command: "docker-build", Version: "490.0.0"}
		if gotProject != "tonym-us" || gotTopic != "build-topic" || gotObj != wantBC {
			t.Errorf("got (%q, %q, %+v), want (tonym-us, build-topic, %+v)", gotProject, gotTopic, gotObj, wantBC)
		}
	})

	t.Run("missing positional args", func(t *testing.T) {
		for _, args := range [][]string{
			{"set-object", "bkt"},
			{"sync-down", "bkt"},
			{"active-version", "bkt"},
			{"get-object", "bkt"},
			{"pub-sub-build", "proj", "topic"},
		} {
			var stdout, stderr bytes.Buffer
			if err := run(args, &stdout, &stderr, cliDeps{}); err == nil {
				t.Errorf("run(%v) expected usage error", args)
			}
		}
	})
}

func Test_run_githubRelease(t *testing.T) {
	t.Run("parses flags and GH_TOKEN", func(t *testing.T) {
		t.Setenv("GH_TOKEN", "secret-token")
		var got github.GithubArgs
		deps := cliDeps{
			githubRelease: func(args github.GithubArgs) error {
				got = args
				return nil
			},
		}
		var stdout, stderr bytes.Buffer
		err := run([]string{
			"github-release",
			"-owner", "tonymet",
			"-repo", "gcloud-lite",
			"-tag", "490.0.0",
			"-file", "release.tar.gz",
			"-commit", "deadbeef",
			"-k", "projects/p/locations/l/keyRings/r/cryptoKeys/k/cryptoKeyVersions/1",
		}, &stdout, &stderr, deps)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Token != "secret-token" || got.Owner != "tonymet" || got.Repo != "gcloud-lite" ||
			got.Tag != "490.0.0" || got.File != "release.tar.gz" || got.Commit != "deadbeef" ||
			got.KeyPath == "" {
			t.Errorf("unexpected parsed GithubArgs: %+v", got)
		}
	})

	t.Run("ErrReleaseExists logs to stderr and succeeds", func(t *testing.T) {
		deps := cliDeps{
			githubRelease: func(args github.GithubArgs) error {
				return misc.ErrReleaseExists
			},
		}
		var stdout, stderr bytes.Buffer
		err := run([]string{"github-release", "-tag", "490.0.0"}, &stdout, &stderr, deps)
		if err != nil {
			t.Fatalf("expected nil error on ErrReleaseExists, got: %v", err)
		}
		if !strings.Contains(stderr.String(), "Release Exists: 490.0.0") {
			t.Errorf("stderr = %q, expected Release Exists message", stderr.String())
		}
	})

	t.Run("propagates other errors", func(t *testing.T) {
		wantErr := errors.New("upload failed")
		deps := cliDeps{
			githubRelease: func(args github.GithubArgs) error {
				return wantErr
			},
		}
		var stdout, stderr bytes.Buffer
		err := run([]string{"github-release", "-tag", "490.0.0"}, &stdout, &stderr, deps)
		if !errors.Is(err, wantErr) {
			t.Errorf("got %v, want %v", err, wantErr)
		}
	})
}

func Test_run_kmsSign(t *testing.T) {
	t.Run("signs input file to output file", func(t *testing.T) {
		dir := t.TempDir()
		inPath := filepath.Join(dir, "input.bin")
		outPath := filepath.Join(dir, "input.bin.sig")
		if err := os.WriteFile(inPath, []byte("payload-bytes"), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}

		var gotKeypath string
		deps := cliDeps{
			signAsymmetric: func(w io.Writer, name string, message io.Reader) error {
				gotKeypath = name
				data, err := io.ReadAll(message)
				if err != nil {
					return err
				}
				if string(data) != "payload-bytes" {
					t.Errorf("message = %q, want payload-bytes", string(data))
				}
				_, err = w.Write([]byte("mock-sig"))
				return err
			},
		}
		var stdout, stderr bytes.Buffer
		err := run([]string{"kms-sign", "-file", inPath, "-out", outPath, "-k", "key/v1"}, &stdout, &stderr, deps)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if gotKeypath != "key/v1" {
			t.Errorf("keypath = %q, want key/v1", gotKeypath)
		}
		sig, err := os.ReadFile(outPath)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		if string(sig) != "mock-sig" {
			t.Errorf("sig = %q, want mock-sig", string(sig))
		}
	})

	t.Run("returns error when input file is missing", func(t *testing.T) {
		dir := t.TempDir()
		outPath := filepath.Join(dir, "out.sig")
		deps := cliDeps{
			signAsymmetric: func(w io.Writer, name string, message io.Reader) error {
				return nil
			},
		}
		var stdout, stderr bytes.Buffer
		err := run([]string{"kms-sign", "-file", filepath.Join(dir, "nope"), "-out", outPath}, &stdout, &stderr, deps)
		if err == nil {
			t.Fatal("expected error for missing input file")
		}
	})

	t.Run("propagates sign error", func(t *testing.T) {
		dir := t.TempDir()
		inPath := filepath.Join(dir, "input.bin")
		outPath := filepath.Join(dir, "out.sig")
		if err := os.WriteFile(inPath, []byte("x"), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		wantErr := errors.New("kms unavailable")
		deps := cliDeps{
			signAsymmetric: func(w io.Writer, name string, message io.Reader) error {
				return wantErr
			},
		}
		var stdout, stderr bytes.Buffer
		err := run([]string{"kms-sign", "-file", inPath, "-out", outPath}, &stdout, &stderr, deps)
		if !errors.Is(err, wantErr) {
			t.Errorf("got %v, want %v", err, wantErr)
		}
	})
}
