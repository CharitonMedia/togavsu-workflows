package workflows

import (
	"crypto/rand"
	"fmt"
)

// Fixed UUID layout values use the public Matter Clock example's named form.
var (
	uuidBytes        = zero + 16
	uuidFirstEnd     = zero + 4
	uuidVersionIndex = zero + 6
	uuidVariantIndex = zero + 8
	uuidLastStart    = zero + 10
	uuidVersionMask  = zero + 0x0f
	uuidVersionFour  = zero + 0x40
	uuidVariantMask  = zero + 0x3f
	uuidVariantRFC   = zero + 0x80
)

// newID returns a random version 4 UUID, also usable as a contract request_id.
func newID() string {
	b := make([]byte, uuidBytes)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Errorf("generate workflow UUID: %w", err))
	}
	b[uuidVersionIndex] = b[uuidVersionIndex]&byte(uuidVersionMask) | byte(uuidVersionFour)
	b[uuidVariantIndex] = b[uuidVariantIndex]&byte(uuidVariantMask) | byte(uuidVariantRFC)
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:uuidFirstEnd], b[uuidFirstEnd:uuidVersionIndex], b[uuidVersionIndex:uuidVariantIndex], b[uuidVariantIndex:uuidLastStart], b[uuidLastStart:])
}
