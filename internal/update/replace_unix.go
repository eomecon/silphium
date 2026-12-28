//go:build unix

package update

import (
	"fmt"
	"os"
)

// replaceBinary backs up the current executable and moves staged into its
// place. The backup is copied first: if copying fails, the rename has not
// happened and the working binary is still in place.
func replaceBinary(real, staged, current string, noBackup bool) (string, error) {
	backup := ""
	if !noBackup && current != "" {
		backup = real + ".bak-" + current
		if err := copyFile(real, backup); err != nil {
			return "", fmt.Errorf("备份 %s 失败: %w", real, err)
		}
	}
	if err := os.Rename(staged, real); err != nil {
		return "", fmt.Errorf("替换 %s 失败: %w", real, err)
	}
	return backup, nil
}
