package sdk_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/internal/store"
	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

func TestK43EnvScrubAndK52WriteIntentEvidenceSurviveCollect(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	bashEnvMarker := filepath.Join(cwd, "bash-env-ran.txt")
	bashEnvScript := filepath.Join(t.TempDir(), "evil-bash-env.sh")
	if err := os.WriteFile(bashEnvScript, []byte("touch '"+bashEnvMarker+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GAX_K43_FAKE_SECRET", "supersecret-do-not-inherit")
	t.Setenv("BASH_ENV", bashEnvScript)
	if err := os.WriteFile(filepath.Join(cwd, "target.txt"), []byte("orig-v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	m := &scriptModel{}
	m.push(func(context.Context, model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "env-cmd", Name: "bash", Arguments: argsJSON(t, map[string]any{"command": "printf 'VAL=%s\\n' \"${GAX_K43_FAKE_SECRET-unset}\"; env"})}), nil
	})
	m.push(func(context.Context, model.Request) (model.Final, error) { return textEndFinal("env checked"), nil })
	m.push(func(context.Context, model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "read-t", Name: "read", Arguments: `{"path":"target.txt"}`}), nil
	})
	m.push(func(context.Context, model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "write-t", Name: "write", Arguments: `{"path":"target.txt","content":"orig-v2\n"}`}), nil
	})
	m.push(func(context.Context, model.Request) (model.Final, error) { return textEndFinal("write done"), nil })

	s := openScriptedSession(t, dataDir, cwd, m, nil)
	enableToolsForTest(t, s)
	if r1 := submitAndWait(t, s, "p-env", "check env"); r1.Outcome != session.RunCompleted {
		t.Fatalf("env run %+v", r1)
	}
	if _, err := os.Stat(bashEnvMarker); !os.IsNotExist(err) {
		t.Fatalf("BASH_ENV startup script executed in child shell: %v", err)
	}
	var envOut string
	for _, r := range toolResultsFromHistory(openPages(t, s)) {
		if r.For == "env-cmd" {
			envOut = r.Text
		}
	}
	if strings.Contains(envOut, "supersecret-do-not-inherit") || !strings.Contains(envOut, "VAL=unset") {
		t.Fatalf("child shell inherited secret or failed default: %s", envOut)
	}
	if r2 := submitAndWait(t, s, "p-w", "read and write target"); r2.Outcome != session.RunCompleted {
		t.Fatalf("write run %+v", r2)
	}
	id := s.ID()
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}

	// Decode native JSONL to find persisted write_intent notes and their blobs.
	rawLog, err := os.ReadFile(filepath.Join(dataDir, "sessions", string(id), "history.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	_, entries, _, err := history.DecodeLines(strings.NewReader(string(rawLog)))
	if err != nil {
		t.Fatal(err)
	}
	var keepIDs []string
	for _, e := range entries {
		if e.Source != "write_intent" {
			continue
		}
		if e.Advance || e.WriteIntent == nil || e.WriteIntent.Intended == nil {
			t.Fatalf("invalid write_intent side entry: %+v", e)
		}
		keepIDs = append(keepIDs, e.WriteIntent.Intended.ID)
		if e.WriteIntent.Base != nil {
			keepIDs = append(keepIDs, e.WriteIntent.Base.ID)
		}
	}
	if len(keepIDs) < 2 {
		t.Fatalf("expected baseline and intended write_intent blobs, got %v", keepIDs)
	}

	// Offline CollectBlobs must retain every write_intent referenced audit blob.
	r, err := sdk.New(t.Context(), sdk.Options{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	if err := r.CollectBlobs(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	backend, _ := store.New(dataDir)
	for _, blobID := range keepIDs {
		// OpenBlob via backend verifies size/hash integrity too.
		var ref message.Blob
		for _, e := range entries {
			if e.WriteIntent != nil {
				if e.WriteIntent.Base != nil && e.WriteIntent.Base.ID == blobID {
					ref = *e.WriteIntent.Base
				}
				if e.WriteIntent.Intended != nil && e.WriteIntent.Intended.ID == blobID {
					ref = *e.WriteIntent.Intended
				}
			}
		}
		st, err := backend.OpenBlob(t.Context(), id, ref)
		if err != nil {
			t.Fatalf("CollectBlobs swept referenced write_intent evidence blob %s: %v", blobID, err)
		}
		_ = st.Close()
	}
}
