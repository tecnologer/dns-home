// Command sign creates the release signing key pair and signs release checksums.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/urfave/cli/v3"
)

func main() {
	if err := newCommand().Run(context.Background(), os.Args); err != nil {
		slog.Error("sign failed", "error", err)
		os.Exit(1)
	}
}

func newCommand() *cli.Command {
	return &cli.Command{
		Name:  "sign",
		Usage: "manage the dns-home release signing key",
		Commands: []*cli.Command{
			{
				Name:   "genkey",
				Usage:  "print a new ed25519 key pair",
				Action: genkey,
			},
			{
				Name:      "sign",
				Usage:     "write FILE.sig, an ed25519 signature of FILE",
				ArgsUsage: "FILE",
				Flags: []cli.Flag{
					&cli.StringFlag{
						Name:     "key",
						Usage:    "base64 private key seed from genkey",
						Sources:  cli.EnvVars("RELEASE_SIGNING_KEY"),
						Required: true,
					},
				},
				Action: sign,
			},
		},
	}
}

func genkey(_ context.Context, _ *cli.Command) error {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return fmt.Errorf("generating key: %w", err)
	}

	b64 := base64.StdEncoding
	_, _ = fmt.Fprintf(os.Stdout, "public key (paste into releasePublicKey in internal/update/update.go):\n  %s\n", b64.EncodeToString(pub))
	_, _ = fmt.Fprintf(os.Stdout, "private key (store as the RELEASE_SIGNING_KEY GitHub secret, keep it nowhere else):\n  %s\n",
		b64.EncodeToString(priv.Seed()))

	return nil
}

func sign(_ context.Context, cmd *cli.Command) error {
	file := filepath.Clean(cmd.Args().First())
	if file == "." {
		return errors.New("missing FILE argument")
	}

	// An unset Actions secret expands to "", which still satisfies Required.
	if cmd.String("key") == "" {
		return errors.New("--key is empty: is the RELEASE_SIGNING_KEY secret set?")
	}

	seed, err := base64.StdEncoding.DecodeString(cmd.String("key"))
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("--key must be the base64 private key printed by genkey")
	}

	data, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("reading %s: %w", file, err)
	}

	sig := ed25519.Sign(ed25519.NewKeyFromSeed(seed), data)

	if err := os.WriteFile(file+".sig", sig, 0o644); err != nil { //nolint:gosec // signatures are public
		return fmt.Errorf("writing signature: %w", err)
	}

	return nil
}
