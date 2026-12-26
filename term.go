package main

import (
	"os"
	"syscall"
	"unsafe"
)

type winsize struct {
	Row uint16
	Col uint16
	_   uint16
	_   uint16
}

//nolint:gosec // Linux ioctl requires unsafe.Pointer
func isTerminal(f *os.File) bool {
	var t syscall.Termios
	_, _, errno := syscall.Syscall(
		syscall.SYS_IOCTL,
		f.Fd(),
		uintptr(syscall.TCGETS),
		uintptr(unsafe.Pointer(&t)),
	)
	return errno == 0
}

// termSize reports 80 columns and 0 (unknown) rows when stdout is not a terminal.
//
//nolint:gosec // Linux ioctl requires unsafe.Pointer
func termSize() (cols, rows int) {
	var ws winsize
	_, _, errno := syscall.Syscall(
		syscall.SYS_IOCTL,
		uintptr(os.Stdout.Fd()),
		uintptr(syscall.TIOCGWINSZ),
		uintptr(unsafe.Pointer(&ws)),
	)
	if errno != 0 || ws.Col == 0 {
		return 80, 0
	}
	return int(ws.Col), int(ws.Row)
}

//nolint:gosec // Linux ioctl requires unsafe.Pointer
func enableRawMode() (orig syscall.Termios, err error) {
	fd := uintptr(os.Stdin.Fd())
	_, _, errno := syscall.Syscall(
		syscall.SYS_IOCTL, fd,
		uintptr(syscall.TCGETS),
		uintptr(unsafe.Pointer(&orig)),
	)
	if errno != 0 {
		return orig, errno
	}

	raw := orig
	raw.Iflag &^= syscall.IXON
	raw.Lflag &^= syscall.ICANON | syscall.ECHO | syscall.ISIG
	raw.Cc[syscall.VMIN] = 1
	raw.Cc[syscall.VTIME] = 0

	_, _, errno = syscall.Syscall(
		syscall.SYS_IOCTL, fd,
		uintptr(syscall.TCSETS),
		uintptr(unsafe.Pointer(&raw)),
	)
	if errno != 0 {
		return orig, errno
	}
	return orig, nil
}

//nolint:gosec // Linux ioctl requires unsafe.Pointer
func restoreTermMode(t syscall.Termios) {
	fd := uintptr(os.Stdin.Fd())
	_, _, _ = syscall.Syscall(
		syscall.SYS_IOCTL, fd,
		uintptr(syscall.TCSETS),
		uintptr(unsafe.Pointer(&t)),
	)
}
