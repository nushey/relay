package changes

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

func linkDir(target, link string) (err error) {
	target, err = filepath.Abs(target)
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	if err := os.Mkdir(link, 0700); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(link)
		}
	}()
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return fmt.Errorf("open junction %s: %w", link, err)
	}
	defer windows.CloseHandle(handle)
	data := mountPoint(target)
	var returned uint32
	if err := windows.DeviceIoControl(handle, windows.FSCTL_SET_REPARSE_POINT, &data[0], uint32(len(data)), nil, 0, &returned, nil); err != nil {
		return fmt.Errorf("create junction %s: %w", link, err)
	}
	return nil
}

func mountPoint(target string) []byte {
	substitute := utf16.Encode([]rune(`\??\` + target))
	printed := utf16.Encode([]rune(target))
	paths := append(append(append(substitute, 0), printed...), 0)
	le := binary.LittleEndian
	data := le.AppendUint32(nil, windows.IO_REPARSE_TAG_MOUNT_POINT)
	data = le.AppendUint16(data, uint16(8+2*len(paths)))
	data = le.AppendUint16(data, 0)
	data = le.AppendUint16(data, 0)
	data = le.AppendUint16(data, uint16(2*len(substitute)))
	data = le.AppendUint16(data, uint16(2*len(substitute)+2))
	data = le.AppendUint16(data, uint16(2*len(printed)))
	for _, unit := range paths {
		data = le.AppendUint16(data, unit)
	}
	return data
}
