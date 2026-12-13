package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// In Docker, BackTrackarr starts as root only to make its data folder its
// own, then gives up root for good before it opens anything or listens. So
// the compose file needs no busybox helper and no "user:" line.
//
// It only happens when BackTrackarr runs as root with DATA_DIR set, which is
// how the image starts it. Started as another user (the Linux service, or a
// "user:" line), nothing changes.

const defaultID = 65532

// idFromEnv reads PUID or PGID, as linuxserver images do.
func idFromEnv(k string) int {
	if n, err := strconv.Atoi(os.Getenv(k)); err == nil && n > 0 {
		return n
	}
	return defaultID
}

// ownAll gives dir and everything in it to uid:gid, touching only what is
// someone else's, so a second start is quick. Folders mounted inside it from
// elsewhere (an import folder from the host) are left alone.
func ownAll(dir string, uid, gid int) (int, error) {
	var top uint64
	if st, err := os.Stat(dir); err == nil {
		if s, ok := st.Sys().(*syscall.Stat_t); ok {
			top = uint64(s.Dev)
		}
	}
	n := 0
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return nil
		}
		if uint64(st.Dev) != top {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if int(st.Uid) != uid || int(st.Gid) != gid {
			if err := os.Lchown(p, uid, gid); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}

// dropRoot runs before anything is opened.
//
// A stack that runs it as root on purpose keeps working as before: PUID=0
// says so, and so does a container that may not change owners or users
// (cap_drop: ALL, keeping only DAC_OVERRIDE to read other apps' files).
func dropRoot() error {
	dir := os.Getenv("DATA_DIR")
	if os.Getuid() != 0 || dir == "" || os.Getenv("PUID") == "0" {
		return nil
	}
	keep := func(why error) error {
		fmt.Fprintf(os.Stderr, "Staying root, as before: %v. Give the container CHOWN, SETUID and SETGID, or set PUID=0 to hide this.\n", why)
		return nil
	}
	uid, gid := idFromEnv("PUID"), idFromEnv("PGID")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("data folder %s: %w", dir, err)
	}
	n, err := ownAll(dir, uid, gid)
	if errors.Is(err, syscall.EPERM) {
		return keep(fmt.Errorf("not allowed to change who owns %s", dir))
	}
	if err != nil {
		return fmt.Errorf("couldn't make the data folder %s belong to %d:%d: %w", dir, uid, gid, err)
	}
	if n > 0 {
		fmt.Fprintf(os.Stderr, "Data folder: gave %d files and folders to %d:%d\n", n, uid, gid)
	}
	// Go applies these to every thread of the program.
	if err := syscall.Setgroups(nil); err != nil {
		return keep(fmt.Errorf("not allowed to change user: %w", err))
	}
	if err := syscall.Setgid(gid); err != nil {
		return keep(fmt.Errorf("not allowed to change user: %w", err))
	}
	if err := syscall.Setuid(uid); err != nil {
		syscall.Setgid(0)
		return keep(fmt.Errorf("not allowed to change user: %w", err))
	}
	if os.Getuid() == 0 || os.Geteuid() == 0 {
		return fmt.Errorf("still root after giving it up")
	}
	return nil
}
