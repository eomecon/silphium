package access

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

func randomID(prefix string, bytesLen int) string {
	buf := make([]byte, bytesLen)
	if _, err := rand.Read(buf); err != nil {
		panic(fmt.Sprintf("access: crypto/rand failed: %v", err))
	}
	return prefix + hex.EncodeToString(buf)
}

func randomBytes(n int) ([]byte, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	return buf, nil
}
