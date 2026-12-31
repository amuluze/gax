package sdk_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

func noteToolReg(name, source string) tool.Registration {
	return tool.Registration{
		Name: name, Version: "1", Source: source, Effect: tool.Read,
		Schema: `{"type":"object","properties":{}}`,
		New: func(message.SessionID) (tool.Tool, error) {
			return toolFunc(func(context.Context, tool.Invocation, func(tool.Progress) error) (message.Result, error) {
				return message.Result{Status: message.ResultOK}, nil
			}), nil
		},
	}
}

func TestNewRejectsToolNameConflictsAtAssembly(t *testing.T) {
	cases := []struct {
		name  string
		tools []tool.Registration
		want  string
	}{
		{"duplicate-custom", []tool.Registration{noteToolReg("alpha", "a"), noteToolReg("alpha", "b")}, "duplicate tool \"alpha\""},
		{"builtin-bash", []tool.Registration{noteToolReg("bash", "a")}, "conflicts with builtin tool"},
		{"builtin-read", []tool.Registration{noteToolReg("read", "a")}, "conflicts with builtin tool"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := sdk.New(t.Context(), sdk.Options{DataDir: t.TempDir(), Tools: tc.tools})
			if !errors.Is(err, session.ErrConflict) {
				t.Fatalf("sdk.New err = %v, want ErrConflict", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q must mention %q", err, tc.want)
			}
		})
	}
	t.Run("unique-names-open", func(t *testing.T) {
		r, err := sdk.New(t.Context(), sdk.Options{DataDir: t.TempDir(), Tools: []tool.Registration{noteToolReg("alpha", "a"), noteToolReg("beta", "b")}})
		if err != nil {
			t.Fatalf("sdk.New: %v", err)
		}
		defer r.Close(context.Background())
		s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: t.TempDir()})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer s.Close(context.Background())
	})
	t.Run("offline-keeps-g91", func(t *testing.T) {
		_, err := sdk.New(t.Context(), sdk.Options{OfflineDemo: true, Tools: []tool.Registration{noteToolReg("alpha", "a"), noteToolReg("alpha", "b")}})
		if !errors.Is(err, session.ErrUnsupported) {
			t.Fatalf("OfflineDemo with Tools err = %v, want ErrUnsupported", err)
		}
	})
}

func TestCancelCompactStaleIDsReportErrStale(t *testing.T) {
	m := &scriptModel{}
	s := openScriptedSession(t, filepath.Join(t.TempDir(), "data"), t.TempDir(), m, nil)
	for _, id := range []string{"never-started", ""} {
		if err := s.History().CancelCompact(t.Context(), id); !errors.Is(err, session.ErrStale) {
			t.Fatalf("CancelCompact(%q) err = %v, want ErrStale", id, err)
		}
	}
}
