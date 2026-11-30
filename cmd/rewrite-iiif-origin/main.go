package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/lehigh-university-libraries/scribe/internal/database"
	"github.com/lehigh-university-libraries/scribe/internal/originmigration"
	"github.com/lehigh-university-libraries/scribe/internal/store"
)

func main() {
	from := flag.String("from", "", "old explicit HTTP(S) origin")
	to := flag.String("to", "", "new explicit HTTP(S) origin")
	name := flag.String("database", "scribe", "scribe or triplet")
	apply := flag.Bool("apply", false, "commit changes; default is dry-run")
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, *name, *from, *to, !*apply); err != nil {
		// SQL errors may contain a persisted value. Keep failure output bounded.
		fmt.Fprintln(os.Stderr, "IIIF origin migration failed. Check origins, schema, unfinished work, and database access; dry-run before retrying.")
		os.Exit(1)
	}
}

func run(ctx context.Context, name, from, to string, dryRun bool) error {
	if err := originmigration.ValidateOrigin(from); err != nil {
		return err
	}
	if err := originmigration.ValidateOrigin(to); err != nil {
		return err
	}
	pool, err := database.NewPoolContext(ctx, os.Getenv("DATABASE_DSN"), nil)
	if err != nil {
		return err
	}
	defer pool.Close()
	var selected string
	if err := pool.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&selected); err != nil {
		return err
	}
	if selected != name {
		return fmt.Errorf("database selection mismatch")
	}
	count, err := originmigration.Rewrite(ctx, pool, name, from, to, dryRun, os.Stdout, func(ctx context.Context, tx *sql.Tx) error { return store.RebuildOriginProjections(ctx, tx, from, to) })
	if err != nil {
		return err
	}
	fmt.Printf("database=%s rows=%d dry-run=%t\n", name, count, dryRun)
	return nil
}
