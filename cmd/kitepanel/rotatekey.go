package main

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/kitepanel/kitepanel/internal/config"
	"github.com/kitepanel/kitepanel/internal/secure"
	"github.com/kitepanel/kitepanel/internal/store"
)

// keyIDSetting names the key the database's encrypted values were written with.
const keyIDSetting = "secret_key_id"

// loadSealer returns the panel's key, after finishing a key change that was cut off.
func loadSealer(st *store.Store, dir string) (*secure.Sealer, error) {
	kv, err := st.Settings(context.Background())
	if err != nil {
		return nil, err
	}
	if err := secure.UseNext(dir, kv[keyIDSetting]); err != nil {
		return nil, fmt.Errorf("encryption key: %w", err)
	}
	return secure.LoadSealer(dir)
}

// rotateKey replaces the key that encrypts stored passwords, tokens and two-factor secrets.
func rotateKey(args []string) error {
	cfg, err := config.Load(args)
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return errors.New("the panel is running: stop it first (systemctl stop kitepanel)")
	}
	defer l.Close()
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	n, err := changeKey(st, cfg.DataDir)
	if err != nil {
		return fmt.Errorf("the key was not changed: %w", err)
	}
	st.Audit(context.Background(), nil, "cli", "panel.key_rotated", fmt.Sprintf("%d values", n), "")
	fmt.Printf("New encryption key in use; %d stored secrets were encrypted again.\n", n)
	fmt.Println("Backups made before this carry the old key inside them and can still be restored.")
	return nil
}

func changeKey(st *store.Store, dir string) (int, error) {
	old, err := loadSealer(st, dir)
	if err != nil {
		return 0, err
	}
	next, err := secure.NextSealer(dir)
	if err != nil {
		return 0, err
	}
	n, err := st.Reseal(context.Background(), func(v string) (string, bool) {
		plain, err := old.Open(v)
		if err != nil {
			return "", false
		}
		return next.Seal(plain), true
	}, map[string]string{keyIDSetting: next.ID()})
	if err != nil {
		return 0, err
	}
	return n, secure.UseNext(dir, next.ID())
}
