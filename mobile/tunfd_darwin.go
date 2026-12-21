//go:build darwin

package mobile

import (
	"os"
	"syscall"

	"golang.zx2c4.com/wireguard/tun"

	"github.com/vpavlin/shrooms/internal/wg"
)

// createTUNFromFD opens a utun the caller already holds.
//
// wireguard-go's CreateTUNFromFile closes the file when it fails. The caller
// closes fd on that error too, which is correct on Linux, where the
// unmonitored constructor leaves the descriptor open. Handing CreateTUNFromFile
// the caller's fd made both closes land on one number, and a reused descriptor
// (a delivery socket, say) was the second victim. The dup is the one
// CreateTUNFromFile owns. On success the caller does not close fd, so this
// does.
func createTUNFromFD(fd int) (tun.Device, error) {
	dup, err := syscall.Dup(fd)
	if err != nil {
		return nil, err
	}
	dev, err := tun.CreateTUNFromFile(os.NewFile(uintptr(dup), "tun"), wg.DefaultMTU)
	if err != nil {
		return nil, err
	}
	_ = syscall.Close(fd)
	return dev, nil
}
