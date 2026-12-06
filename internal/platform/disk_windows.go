//go:build windows

package platform

import "golang.org/x/sys/windows"

// FreeDiskSpace returns the bytes available to the current user, after any
// quota, on the volume that holds the directory path.
func FreeDiskSpace(path string) (uint64, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var available uint64
	if err := windows.GetDiskFreeSpaceEx(name, &available, nil, nil); err != nil {
		return 0, err
	}
	return available, nil
}
