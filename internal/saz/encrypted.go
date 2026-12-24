package saz

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"crypto/aes"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"io"
)

// Fiddler protects an archive the way WinZip does (https://www.winzip.com/en/support/aes-encryption/):
// each file is encrypted with AES, and the names stay readable. A file has a salt,
// two bytes that tell a wrong password, the content, and a code that proves that
// nobody has changed it.
const (
	methodAES = 99     // in the place of the way in which the file is compressed
	extraAES  = 0x9901 // the field that has the real one
	checkSize = 2
	codeSize  = 10
)

var (
	errNoPassword    = errors.New("this archive is protected with a password. To open it, set TRAFFICMCP_SAZ_PASSWORD and run trafficmcp saz import")
	errWrongPassword = errors.New("the password for this archive is wrong")
	errOldEncryption = errors.New("this archive is protected with a password in the old way of ZIP files, which trafficmcp cannot read. Save it with AES, or without a password")
	errChanged       = errors.New("an encrypted file is damaged")
)

// isProtected says whether an error is about the password. Then it is the same for
// all files.
func isProtected(err error) bool {
	return errors.Is(err, errNoPassword) || errors.Is(err, errWrongPassword) || errors.Is(err, errOldEncryption)
}

// decrypt returns a reader for the content of an encrypted file. The content is
// checked first, so it is in memory, but never more than limit and a bit.
func decrypt(file *zip.File, password string, limit int64) (io.Reader, error) {
	keySize, method, ok := aesField(file.Extra)
	switch {
	case file.Method != methodAES || !ok:
		return nil, errOldEncryption
	case password == "":
		return nil, errNoPassword
	case method != zip.Store && method != zip.Deflate:
		return nil, zip.ErrAlgorithm
	}
	raw, err := file.OpenRaw()
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(raw, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errPart
	}
	saltSize := keySize / 2
	if len(data) < saltSize+checkSize+codeSize {
		return nil, errChanged
	}
	salt, check := data[:saltSize], data[saltSize:saltSize+checkSize]
	content, code := data[saltSize+checkSize:len(data)-codeSize], data[len(data)-codeSize:]

	// The number of rounds and SHA-1 are given by the format.
	keys, err := pbkdf2.Key(sha1.New, password, salt, 1000, 2*keySize+checkSize)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare(keys[2*keySize:], check) != 1 {
		return nil, errWrongPassword
	}
	signer := hmac.New(sha1.New, keys[keySize:2*keySize])
	signer.Write(content)
	if !hmac.Equal(signer.Sum(nil)[:codeSize], code) {
		return nil, errChanged
	}
	if err := flipAES(content, keys[:keySize]); err != nil {
		return nil, err
	}
	if method == zip.Store {
		return bytes.NewReader(content), nil
	}
	return flate.NewReader(bytes.NewReader(content)), nil
}

// aesField reads the size of the key in bytes, and how the content is compressed.
func aesField(extra []byte) (keySize int, method uint16, ok bool) {
	for len(extra) >= 4 {
		id, size := binary.LittleEndian.Uint16(extra), int(binary.LittleEndian.Uint16(extra[2:]))
		extra = extra[4:]
		if size > len(extra) {
			break
		}
		// Two bytes for the version, "AE", one for the strength, two for the method.
		if id == extraAES && size >= 7 && extra[4] >= 1 && extra[4] <= 3 {
			return 8 + 8*int(extra[4]), binary.LittleEndian.Uint16(extra[5:]), true
		}
		extra = extra[size:]
	}
	return 0, 0, false
}

// flipAES decrypts data in its place. The format counts the blocks from 1, with the
// lowest byte first. cipher.NewCTR of the standard library has it last, so it does
// not fit.
func flipAES(data, key []byte) error {
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	var counter, mask [aes.BlockSize]byte
	for number := uint64(1); len(data) > 0; number++ {
		binary.LittleEndian.PutUint64(counter[:], number)
		block.Encrypt(mask[:], counter[:])
		data = data[subtle.XORBytes(data, data, mask[:]):]
	}
	return nil
}
