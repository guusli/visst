package main

import (
	"context"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/guusli/visst/server/internal/api"
	"github.com/guusli/visst/server/internal/railscompat"
)

const usage = "usage: visst-api [create-user EMAIL | reset-password EMAIL]"

// runCommand runs what the server's owner does by hand instead of serving.
func runCommand(ctx context.Context, args []string, pool *pgxpool.Pool, cookies *railscompat.Cookies, decryptor *railscompat.Decryptor) error {
	if len(args) != 2 {
		return fmt.Errorf("%s", usage)
	}
	server := api.NewServer(pool, cookies, decryptor, nil, api.Config{})
	var password string
	var err error
	switch args[0] {
	case "create-user":
		password, err = server.CreateUser(ctx, args[1])
	case "reset-password":
		password, err = server.ResetPassword(ctx, args[1])
	default:
		return fmt.Errorf("%s", usage)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", args[0], err)
	}
	_, err = fmt.Fprintf(os.Stdout, "New password for %s: %s\nSign in with it, then change it in Settings.\n", args[1], password)
	return err
}
