package main

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

//nolint:gosec // Linux PTY ioctls require unsafe.Pointer.
func TestRawModeDisablesFlowControlAndPreservesOutput(t *testing.T) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := master.Close(); err != nil {
			t.Error(err)
		}
	})
	ioctl := func(file *os.File, request uintptr, value unsafe.Pointer) {
		t.Helper()
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, file.Fd(), request, uintptr(value))
		if errno != 0 {
			t.Fatalf("ioctl %#x: %v", request, errno)
		}
	}
	var unlock int32
	ioctl(master, syscall.TIOCSPTLCK, unsafe.Pointer(&unlock))
	var number uint32
	ioctl(master, syscall.TIOCGPTN, unsafe.Pointer(&number))
	slavePath := "/dev/pts/" + strconv.FormatUint(uint64(number), 10)
	slave, err := os.OpenFile(slavePath, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := slave.Close(); err != nil {
			t.Error(err)
		}
	})
	var before syscall.Termios
	ioctl(slave, syscall.TCGETS, unsafe.Pointer(&before))
	before.Iflag |= syscall.IXON | syscall.ICRNL
	before.Oflag |= syscall.OPOST | syscall.ONLCR
	before.Lflag |= syscall.ICANON | syscall.ECHO | syscall.ISIG
	ioctl(slave, syscall.TCSETS, unsafe.Pointer(&before))
	ioctl(slave, syscall.TCGETS, unsafe.Pointer(&before))

	if !isTerminal(slave) {
		t.Error("PTY not recognized as a terminal")
	}

	stdin := os.Stdin
	os.Stdin = slave
	t.Cleanup(func() { os.Stdin = stdin })
	orig, err := enableRawMode()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { restoreTermMode(orig) })
	if orig != before {
		t.Fatal("raw mode did not save the original terminal settings")
	}

	var raw syscall.Termios
	ioctl(slave, syscall.TCGETS, unsafe.Pointer(&raw))
	if want := before.Iflag &^ syscall.IXON; raw.Iflag != want {
		t.Errorf("input flags = %#x, want %#x (IXON disabled)", raw.Iflag, want)
	}
	if raw.Oflag != before.Oflag {
		t.Errorf("output flags = %#x, want %#x", raw.Oflag, before.Oflag)
	}
	if raw.Lflag&(syscall.ICANON|syscall.ECHO|syscall.ISIG) != 0 {
		t.Error("canonical mode, echo, or signals still enabled")
	}
	if raw.Cc[syscall.VMIN] != 1 || raw.Cc[syscall.VTIME] != 0 {
		t.Error("raw mode did not configure immediate single-byte input")
	}

	restoreTermMode(orig)
	var restored syscall.Termios
	ioctl(slave, syscall.TCGETS, unsafe.Pointer(&restored))
	if restored != before {
		t.Fatal("original terminal settings were not restored")
	}
}

func TestIsTerminalRejectsOtherFiles(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = null.Close() }()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = r.Close(), w.Close() }()
	if isTerminal(null) || isTerminal(w) {
		t.Fatal("/dev/null or a pipe was recognized as a terminal")
	}
}

func TestWatchKeysStopDoesNotWaitForBlockedStdinRead(t *testing.T) {
	// Pipe2 gives us blocking FDs like a TTY; os.Pipe uses the runtime poller.
	var fds [2]int
	if err := syscall.Pipe2(fds[:], syscall.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	stdin := os.NewFile(uintptr(fds[0]), "stdin")
	writer := os.NewFile(uintptr(fds[1]), "stdin-writer")
	orig := os.Stdin
	os.Stdin = stdin
	t.Cleanup(func() {
		os.Stdin = orig
		_ = writer.Close() // EOF releases the key reader
		_ = stdin.Close()
	})

	ctx, cancel := context.WithCancel(context.Background())
	stop := watchKeys(ctx, cancel, nil)

	if _, err := writer.Write([]byte{'x'}); err != nil {
		t.Fatal(err)
	}
	waitPipeDrained(t, fds[0])
	cancel()

	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("stop is still waiting for the blocked stdin read")
	}
}

func waitPipeDrained(t *testing.T, fd int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var readable syscall.FdSet
		readable.Bits[fd/64] |= 1 << (fd % 64)
		n, err := syscall.Select(fd+1, &readable, nil, nil, &syscall.Timeval{})
		if err == nil && n == 0 {
			return
		}
		if err != nil && err != syscall.EINTR {
			t.Fatal(err)
		}
		runtime.Gosched()
	}
	t.Fatal("stdin reader never consumed the key")
}
