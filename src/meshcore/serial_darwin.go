package meshcore

import "golang.org/x/sys/unix"

const getTermios, setTermios = unix.TIOCGETA, unix.TIOCSETA

func setSpeed(t *unix.Termios) { t.Ispeed, t.Ospeed = 115200, 115200 }
