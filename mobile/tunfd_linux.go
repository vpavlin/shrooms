//go:build linux

package mobile

import "golang.zx2c4.com/wireguard/tun"

func createTUNFromFD(fd int) (tun.Device, error) {
	dev, _, err := tun.CreateUnmonitoredTUNFromFD(fd)
	return dev, err
}
