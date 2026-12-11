//go:build linux

package native

import (
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
)

// maxFDs — сколько дескрипторов прокладка шлёт за раз (сейчас один — TUN).
const maxFDs = 4

var closeFD = func(fd int) { syscall.Close(fd) }

func setNonblock(fd int) { _ = syscall.SetNonblock(fd, true) }

// Dial подключается к прокладке по VWV_CONTROL. Сокет абстрактный — его видят
// все приложения, поэтому сверяем, что на том конце процесс с нашим uid.
func Dial() (*Conn, error) {
	name := os.Getenv("VWV_CONTROL")
	if name == "" {
		return nil, ErrUnsupported
	}
	uc, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: "@" + name, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("vwebview/native: канал: %w", err)
	}
	if err := checkPeer(uc); err != nil {
		uc.Close()
		return nil, err
	}
	c := newConn(uc)
	// одна sendmsg на сообщение: дескриптор едет с первым байтом строки
	c.wfd = func(b []byte, fd int) error {
		_, _, err := uc.WriteMsgUnix(b, syscall.UnixRights(fd), nil)
		return err
	}
	go c.readLoop(uc)
	return c, nil
}

func checkPeer(uc *net.UnixConn) error {
	raw, err := uc.SyscallConn()
	if err != nil {
		return err
	}
	var cred *syscall.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return err
	}
	if credErr != nil {
		return fmt.Errorf("vwebview/native: чей канал: %w", credErr)
	}
	if int(cred.Uid) != os.Getuid() {
		return errors.New("vwebview/native: канал чужого приложения")
	}
	return nil
}

func (c *Conn) readLoop(uc *net.UnixConn) {
	defer c.shutdown()
	var s splitter
	defer s.drop()
	buf := make([]byte, 64<<10)
	oob := make([]byte, syscall.CmsgSpace(4*maxFDs))
	for {
		n, oobn, _, _, err := uc.ReadMsgUnix(buf, oob)
		lines, ferr := s.feed(buf[:n], rights(oob[:oobn]))
		for _, line := range lines {
			c.handle(&s, line)
		}
		if err != nil || ferr != nil {
			uc.Close()
			return
		}
	}
}

// rights — дескрипторы из SCM_RIGHTS. Детям программы они не нужны.
func rights(oob []byte) []int {
	if len(oob) == 0 {
		return nil
	}
	msgs, err := syscall.ParseSocketControlMessage(oob)
	if err != nil {
		return nil
	}
	var fds []int
	for i := range msgs {
		got, err := syscall.ParseUnixRights(&msgs[i])
		if err != nil {
			continue
		}
		for _, fd := range got {
			syscall.CloseOnExec(fd)
		}
		fds = append(fds, got...)
	}
	return fds
}
