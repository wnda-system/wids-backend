package main

import (
	"bufio"
	"context"
	"database/sql"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
	"golang.org/x/term"

	"github.com/wnda-system/wids-backend/internal/model"
	"github.com/wnda-system/wids-backend/internal/service"
	"github.com/wnda-system/wids-backend/migrations"
)

func cmdMigrate(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: wids migrate up|down|status")
	}
	a, err := setup(ctx)
	if err != nil {
		return err
	}
	defer a.pool.Close()
	sqlDB, err := sql.Open("pgx", a.cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations.FS)
	if err != nil {
		return err
	}
	switch args[0] {
	case "up":
		res, err := p.Up(ctx)
		if err != nil {
			return err
		}
		for _, r := range res {
			fmt.Println("applied", r.Source.Path)
		}
		rm, err := rivermigrate.New(riverpgxv5.New(a.pool), nil)
		if err != nil {
			return err
		}
		rr, err := rm.Migrate(ctx, rivermigrate.DirectionUp, nil)
		if err != nil {
			return err
		}
		for _, v := range rr.Versions {
			fmt.Println("applied river migration", v.Version)
		}
	case "down":
		r, err := p.Down(ctx)
		if err != nil {
			return err
		}
		fmt.Println("rolled back", r.Source.Path, "(River tables are left in place)")
	case "status":
		rs, err := p.Status(ctx)
		if err != nil {
			return err
		}
		for _, s := range rs {
			fmt.Printf("%-8s %s\n", s.State, s.Source.Path)
		}
	default:
		return fmt.Errorf("unknown migrate command %q", args[0])
	}
	return nil
}

func cmdUser(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "create" {
		return fmt.Errorf("usage: wids user create --username U --role admin|viewer [--password P]")
	}
	fs := flag.NewFlagSet("user create", flag.ExitOnError)
	username := fs.String("username", "", "username (3-64 chars: letters, digits, _ . -)")
	role := fs.String("role", "viewer", "admin or viewer")
	password := fs.String("password", "", "password (prompted from stdin if empty)")
	_ = fs.Parse(args[1:])
	if *username == "" {
		return fmt.Errorf("--username is required")
	}
	if *role != "admin" && *role != "viewer" {
		return fmt.Errorf("--role must be admin or viewer")
	}
	pw := *password
	if pw == "" {
		var err error
		if pw, err = readPassword(); err != nil {
			return err
		}
	}
	a, err := setup(ctx)
	if err != nil {
		return err
	}
	defer a.pool.Close()
	svc := service.New(a.repo, nil, nil, a.cfg, nil, a.log)
	if err := svc.CreateUserCLI(ctx, *username, pw, model.Role(*role)); err != nil {
		return err
	}
	fmt.Printf("created %s user %q\n", *role, *username)
	return nil
}

func readPassword() (string, error) {
	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		fmt.Fprint(os.Stderr, "Password: ")
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		return string(b), err
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", fmt.Errorf("reading password from stdin: %w", err)
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func cmdDevice(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "create" {
		return fmt.Errorf("usage: wids device create --name N")
	}
	fs := flag.NewFlagSet("device create", flag.ExitOnError)
	name := fs.String("name", "", "device name")
	_ = fs.Parse(args[1:])
	if strings.TrimSpace(*name) == "" {
		return fmt.Errorf("--name is required")
	}
	a, err := setup(ctx)
	if err != nil {
		return err
	}
	defer a.pool.Close()
	svc := service.New(a.repo, nil, nil, a.cfg, nil, a.log)
	id, key, err := svc.CreateDevice(ctx, strings.TrimSpace(*name))
	if err != nil {
		return err
	}
	fmt.Printf("device %q created (id %d)\nAPI key (shown once, store it now):\n%s\n", *name, id, key)
	return nil
}

// cmdHealthcheck is for distroless containers that have no curl. It needs no
// database settings, only WIDS_LISTEN_ADDR.
func cmdHealthcheck(ctx context.Context) error {
	addr := os.Getenv("WIDS_LISTEN_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return fmt.Errorf("bad WIDS_LISTEN_ADDR %q", addr)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+port+"/api/v1/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz returned %d", resp.StatusCode)
	}
	return nil
}
