package main

import (
	"crypto/hpke"
	"errors"
	"fmt"
	"os"

	"obsignet/internal/atomicfile"
	"obsignet/internal/config"
	"obsignet/internal/keys"
	"obsignet/internal/transport"
)

func initDrive(cfg config.Config) error {
	if err := cfg.PrepareDataDir(); err != nil {
		return err
	}
	if checks, err := readKeyChecks(cfg); err != nil || !checks.Empty() {
		return errors.Join(errors.New("this drive is already initialised"), err)
	}
	roots := keys.NewMasterKeys()
	checks := keys.SealKeyChecks(roots)
	if err := writeNew(cfg.KeyCheckAPath(), checks.A); err != nil {
		return err
	}
	if err := writeNew(cfg.KeyCheckBPath(), checks.B); err != nil {
		return err
	}
	if err := writeUnlockKey(cfg.UnlockKeyPath()); err != nil {
		return err
	}
	if err := writeUnlockKey(cfg.UnlockKeyBPath()); err != nil {
		return err
	}
	seeds, err := twoRootKeys(cfg, roots)
	if err != nil {
		return err
	}
	defer clear(seeds)
	unlockKeys, err := readUnlockKeys(cfg)
	if err != nil {
		return err
	}
	fmt.Printf("Your two Recovery Phrases. Write both down, labelled A and B; they are shown only once and cannot be recovered. Unlocking takes both.\n\n")
	fmt.Printf("Recovery Phrase A:\n%s\n\nRecovery Phrase B:\n%s\n\n", roots.A.RecoveryPhrase(), roots.B.RecoveryPhrase())
	var transportPairs []hpke.PrivateKey
	for _, seed := range [][]byte{seeds[:32], seeds[32:]} {
		pair, err := keys.TransportKeyFrom(seed)
		if err != nil {
			return err
		}
		transportPairs = append(transportPairs, pair)
	}
	fmt.Printf("Gateway fingerprints (check both when a browser first connects; `obsignet fingerprint` shows them again):\n\n")
	fmt.Printf("Unlock Keys:    %s\nTransport keys: %s\n\n", keys.Fingerprint(transport.PublicKeys(unlockKeys)), keys.Fingerprint(transport.PublicKeys(transportPairs)))
	return nil
}

func writeNew(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

func readKeyChecks(cfg config.Config) (keys.KeyChecks, error) {
	var checks keys.KeyChecks
	for _, each := range []struct {
		path  string
		check *[]byte
	}{{cfg.KeyCheckPath(), &checks.V1}, {cfg.KeyCheckAPath(), &checks.A}, {cfg.KeyCheckBPath(), &checks.B}, {cfg.KeyCheckCPath(), &checks.C}} {
		read, err := os.ReadFile(each.path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return keys.KeyChecks{}, err
		}
		*each.check = read
	}
	return checks, nil
}

func writeUnlockKey(path string) error {
	key, err := keys.NewUnlockKey()
	if err != nil {
		return err
	}
	stored, err := key.Bytes()
	if err != nil {
		return err
	}
	return atomicfile.Write(path, stored)
}

func readUnlockKeys(cfg config.Config) ([]hpke.PrivateKey, error) {
	var unlockKeys []hpke.PrivateKey
	for _, path := range []string{cfg.UnlockKeyPath(), cfg.UnlockKeyBPath()} {
		stored, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) && len(unlockKeys) == 1 {
			break
		}
		if err != nil {
			return nil, err
		}
		key, err := keys.ParseUnlockKey(stored)
		if err != nil {
			return nil, err
		}
		unlockKeys = append(unlockKeys, key)
	}
	return unlockKeys, nil
}

func twoRootKeys(cfg config.Config, roots keys.MasterKeys) ([]byte, error) {
	if _, err := os.Stat(cfg.UnlockKeyBPath()); errors.Is(err, os.ErrNotExist) {
		if err := writeUnlockKey(cfg.UnlockKeyBPath()); err != nil {
			return nil, err
		}
	}
	sealedA, errA := os.ReadFile(cfg.TransportAPath())
	sealedB, errB := os.ReadFile(cfg.TransportBPath())
	if errors.Is(errA, os.ErrNotExist) || errors.Is(errB, os.ErrNotExist) {
		a, b := keys.NewTransportSeeds()
		sealedA, sealedB = keys.SealTransportSeeds(roots, a, b)
		clear(a)
		clear(b)
		if err := atomicfile.Write(cfg.TransportAPath(), sealedA); err != nil {
			return nil, err
		}
		if err := atomicfile.Write(cfg.TransportBPath(), sealedB); err != nil {
			return nil, err
		}
	} else if err := errors.Join(errA, errB); err != nil {
		return nil, err
	}
	return keys.OpenTransportSeeds(roots, sealedA, sealedB)
}

func rotateUnlockKey(cfg config.Config) error {
	if checks, err := readKeyChecks(cfg); err != nil || checks.Empty() {
		return errors.Join(errors.New("run `obsignet init` first"), err)
	}
	previous, err := readUnlockKeys(cfg)
	if err != nil {
		return err
	}
	for _, path := range []string{cfg.UnlockKeyPath(), cfg.UnlockKeyBPath()}[:len(previous)] {
		if err := writeUnlockKey(path); err != nil {
			return err
		}
	}
	unlockKeys, err := readUnlockKeys(cfg)
	if err != nil {
		return err
	}
	fmt.Printf("New Unlock Key fingerprint:\n\n%s\n\nEvery browser must re-pin it; until then they refuse to Unlock.\n", keys.Fingerprint(transport.PublicKeys(unlockKeys)))
	return nil
}
