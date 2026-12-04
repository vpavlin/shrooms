//go:build !linux && !darwin

package mobile

import (
	"fmt"
	"runtime"

	"golang.zx2c4.com/wireguard/tun"
)

func createTUNFromFD(int) (tun.Device, error) {
	return nil, fmt.Errorf("tun from an fd is not supported on %s", runtime.GOOS)
}
