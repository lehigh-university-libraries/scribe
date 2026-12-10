package app

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
)

func TestStartupFailureLogsStageAndDatabaseCodeWithoutErrorText(t *testing.T) {
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	cause := &mysql.MySQLError{Number: 1045, Message: "secret-password"}
	err := startupFailure("connect database", fmt.Errorf("private-url: %w", cause))
	if !errors.Is(err, cause) {
		t.Fatal("startup failure did not preserve the cause")
	}
	log := output.String()
	for _, want := range []string{`stage="connect database"`, "mysql_error_code=1045"} {
		if !strings.Contains(log, want) {
			t.Errorf("log %q does not contain %q", log, want)
		}
	}
	for _, secret := range []string{"secret-password", "private-url"} {
		if strings.Contains(log, secret) {
			t.Errorf("log exposed %q", secret)
		}
	}
}

func TestStartupFailureLogsSafeConfigDiagnostic(t *testing.T) {
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	cause := errors.New("llm.lighton.url contains secret-value")
	if err := startupFailure("load config", cause); !errors.Is(err, cause) {
		t.Fatal("startup failure did not preserve the cause")
	}
	if log := output.String(); !strings.Contains(log, "config_check=llm.lighton") || strings.Contains(log, "secret-value") {
		t.Fatalf("unsafe or missing config diagnostic: %s", log)
	}
}
