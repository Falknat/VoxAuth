//go:build (darwin && arm64 && !vwvios) || (linux && (amd64 || arm64))

package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

// --- Единственный экземпляр. ---

// instance — замок первого экземпляра и сокет, через который второй отдаёт
// свои аргументы.
type instance struct {
	lock *os.File
	ln   net.Listener
	path string
}

func instancePaths(id string) (sock, lock string) {
	sum := sha256.Sum256([]byte(id))
	name := "vwv-" + hex.EncodeToString(sum[:8])
	dir := os.TempDir()
	// Путь unix-сокета в macOS — не длиннее 104 байт, в Linux — 108.
	if len(filepath.Join(dir, name+".sock")) > 100 {
		dir = "/tmp"
		name += "-" + strconv.Itoa(os.Getuid())
	}
	return filepath.Join(dir, name+".sock"), filepath.Join(dir, name+".lock")
}

// claimInstance — первый ли это экземпляр. Второй отдаёт аргументы первому.
func claimInstance(id string) (*instance, bool, error) {
	sock, lockPath := instancePaths(id)
	f, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, false, err
		}
		sendArgs(sock)
		return nil, false, nil
	}
	os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		f.Close()
		return nil, false, err
	}
	os.Chmod(sock, 0o600)
	return &instance{lock: f, ln: ln, path: sock}, true, nil
}

func sendArgs(sock string) {
	payload, _ := json.Marshal(os.Args[1:])
	// Первый экземпляр может ещё подниматься: сокета пока нет.
	for i := 0; i < 30; i++ {
		c, err := net.DialTimeout("unix", sock, time.Second)
		if err == nil {
			c.SetDeadline(time.Now().Add(5 * time.Second))
			c.Write(payload)
			c.Close()
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (in *instance) serve(deliver func([]string)) {
	go func() {
		for {
			c, err := in.ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(5 * time.Second))
				raw, err := io.ReadAll(io.LimitReader(c, 1<<20))
				var args []string
				if err == nil && json.Unmarshal(raw, &args) == nil {
					deliver(args)
				}
			}()
		}
	}()
}

func (in *instance) close() {
	in.ln.Close()
	os.Remove(in.path)
	in.lock.Close()
}
