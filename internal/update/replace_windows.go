//go:build windows

package update

import (
	"fmt"
	"os"
)

// replaceBinary moves the running executable aside before putting staged in
// its place. Windows cannot overwrite a running executable in place, but it
// does allow renaming it; the old image stays mapped under its new name until
// this process exits.
func replaceBinary(real, staged, current string, noBackup bool) (string, error) {
	backup := ""
	if !noBackup && current != "" {
		backup = real + ".bak-" + current
		// A backup from an earlier update of the same version may still exist;
		// remove it so the rename has a free destination.
		_ = os.Remove(backup)
		if err := os.Rename(real, backup); err != nil {
			return "", fmt.Errorf("备份 %s 失败: %w", real, err)
		}
	} else {
		old := real + ".old"
		_ = os.Remove(old)
		if err := os.Rename(real, old); err != nil {
			return "", fmt.Errorf("备份 %s 失败: %w", real, err)
		}
		backup = old
	}
	if err := os.Rename(staged, real); err != nil {
		// Put the previous binary back so the install is not left without one.
		_ = os.Rename(backup, real)
		return "", fmt.Errorf("替换 %s 失败: %w", real, err)
	}
	if noBackup || current == "" {
		// Removing the old running image may fail until this process exits;
		// a leftover .old file is harmless and cleaned by the next update.
		_ = os.Remove(backup)
		return "", nil
	}
	return backup, nil
}
