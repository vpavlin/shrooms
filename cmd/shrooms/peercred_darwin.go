//go:build darwin

package main

import "golang.org/x/sys/unix"

func readPeerCred(fd int) (*peerCred, error) {
	u, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil {
		return nil, err
	}
	return &peerCred{Uid: u.Uid}, nil
}
