package meshcore

import "golang.org/x/sys/unix"

const getTermios, setTermios = unix.TCGETS, unix.TCSETS

func setSpeed(t *unix.Termios) {
	t.Cflag |= unix.B115200
	t.Ispeed, t.Ospeed = unix.B115200, unix.B115200
}
