//go:build unix

package changes

import "os"

func linkDir(target, link string) error {
	return os.Symlink(target, link)
}
