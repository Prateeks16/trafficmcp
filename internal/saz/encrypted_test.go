package saz

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

// These were made by another program, bsdtar 3.8.9 of Windows, with
//
//	tar -a -cf x.zip --options zip:encryption=aes256 --passphrase "open sesame" raw/1_c.txt raw/1_s.txt
//
// so they show that decrypt fits the format, and not only its own idea of it.
const encryptedPassword = "open sesame"

var encryptedArchives = map[string]string{
	"aes128": "" +
		"UEsDBBQACQBjAFSXmF0AAAAAAAAAAAAAAAALACsAcmF3LzFfYy50eHR1eAsAAQQAAAAABAAAAAABmQcAAQBBRQEIAFVUDQAHCB4t" +
		"awgeLWsIHi1rXC5m+4gPLdex2m/zqENxZKh4JTlf4l8yfXHciAC4K7+dyUgjtqcyJW6K/UiYfkOCTFjZKbB5AS6fsVeq9nHZOIDE" +
		"XQEPtHLzBX/TlWGAXOuVQJ2nWL6ZkieJ+0ISUEsHCBz7shxdAAAASwAAAFBLAwQUAAkAYwBUl5hdAAAAAAAAAAAAAAAACwArAHJh" +
		"dy8xX3MudHh0dXgLAAEEAAAAAAQAAAAAAZkHAAEAQUUBCABVVA0ABwgeLWsIHi1rCB4ta3MpelBuc5hUqm7em5foceCnbKw0PFi4" +
		"+Le5MsselYknq4mJEgzg9iYsgN76bqia6C0FN1fZWIVu61E5nq2LjBObZ4MTUEsHCN9uI3VEAAAAVAEAAFBLAQIUAxQACQBjAFSX" +
		"mF0c+7IcXQAAAEsAAAALACMAAAAAAAAAAAC2gQAAAAByYXcvMV9jLnR4dHV4CwABBAAAAAAEAAAAAAGZBwABAEFFAQgAVVQFAAEI" +
		"Hi1rUEsBAhQDFAAJAGMAVJeYXd9uI3VEAAAAVAEAAAsAIwAAAAAAAAAAALaBwQAAAHJhdy8xX3MudHh0dXgLAAEEAAAAAAQAAAAA" +
		"AZkHAAEAQUUBCABVVAUAAQgeLWtQSwUGAAAAAAIAAgC4AAAAaQEAAAAA",
	"aes256": "" +
		"UEsDBBQACQBjAFSXmF0AAAAAAAAAAAAAAAALACsAcmF3LzFfYy50eHR1eAsAAQQAAAAABAAAAAABmQcAAQBBRQMIAFVUDQAHCB4t" +
		"awgeLWsIHi1rUYkSWAz6ORzn+xL1G+Z26XDMtzq+nv3FVdBqG7/7ulrEzZ08ipdMs/JNRK8nnFbHJtFyDK6m4cd6U+EolV/4pudN" +
		"jmxrJl2Oci7D84r2K+annD4K/rlHIc92yuvP9khY5lz1AR5QSwcIHPuyHGUAAABLAAAAUEsDBBQACQBjAFSXmF0AAAAAAAAAAAAA" +
		"AAALACsAcmF3LzFfcy50eHR1eAsAAQQAAAAABAAAAAABmQcAAQBBRQMIAFVUDQAHCB4tawgeLWsIHi1ro8xJiwl3RSHjd11FeqSW" +
		"3e9Pya+1H0IDTFfYPNn1HdhXUqT0LdduObtLAsHszmyzAtB9axz/gW1nkOJI1ha4DSEz5uDIw7Maw8lIP1BLBwjfbiN1TAAAAFQB" +
		"AABQSwECFAMUAAkAYwBUl5hdHPuyHGUAAABLAAAACwAjAAAAAAAAAAAAtoEAAAAAcmF3LzFfYy50eHR1eAsAAQQAAAAABAAAAAAB" +
		"mQcAAQBBRQMIAFVUBQABCB4ta1BLAQIUAxQACQBjAFSXmF3fbiN1TAAAAFQBAAALACMAAAAAAAAAAAC2gckAAAByYXcvMV9zLnR4" +
		"dHV4CwABBAAAAAAEAAAAAAGZBwABAEFFAwgAVVQFAAEIHi1rUEsFBgAAAAACAAIAuAAAAHkBAAAAAA==",
	"stored": "" +
		"UEsDBBQACQBjAFSXmF0AAAAAAAAAAAAAAAALACsAcmF3LzFfYy50eHR1eAsAAQQAAAAABAAAAAABmQcAAQBBRQMAAFVUDQAHCB4t" +
		"awgeLWsIHi1rEnyKaygjJmimWQX9QIVTF/LUKbTOsgOYaqkbLZM1q6xOh4MpihTN/J20FmMsGJDEvenGFmJ1qTg9DKCBtmYaTf0r" +
		"Wt5JTHgQvh6wH/21NvkUc6+CqPWj6LxBpaY3MD8qUyNfOxVO4VBLBwgc+7IcZwAAAEsAAABQSwMEFAAJAGMAVJeYXQAAAAAAAAAA" +
		"AAAAAAsAKwByYXcvMV9zLnR4dHV4CwABBAAAAAAEAAAAAAGZBwABAEFFAwAAVVQNAAcIHi1rCB4tawgeLWsyrWKOci5Bso/kzGVq" +
		"2NTqopeBUUj89Jl9mp+MwWamsg1smZAITT9INLEZ6n877LANYnsxXUwTfvfPGTK0AkKFcj30cqdtLcCwXUqvKPaNcsaSlcLFOyXm" +
		"2EIF6MAPBwB5vMD9kgF9hGQuHqf5+Yy6NgiNDX7JRkr+Zysyu2Vr+/WZZYgUD1692QsBcqj5AUVd+H8bsbsiCiCtaRG7DzXEryPL" +
		"8WsLJABRLONnRRdIX1nKcWeDnYxI82+meY/Qv0Nf/1yoSCv/Hg7pEnYJFpYz06CsYLARDo+u7StfgBMWik1ifWks3OyZlwUBDHID" +
		"H6hZ5nmy4edJ2uPA9OndGkDrragq9lygdK9m49KztoNz1thBmfckNmomIeeH4aDZHAkbjD/W+ybl0zZr9XHdGENmzfQ9NMC0gSQv" +
		"Pum/pnMzLQgelFEd2e2lmGSIqjT8TmN97i7xASnP3lutfxsjg9iPes1BiBW5FzKLmc6snU1TYlBLBwjfbiN1cAEAAFQBAABQSwEC" +
		"FAMUAAkAYwBUl5hdHPuyHGcAAABLAAAACwAjAAAAAAAAAAAAtoEAAAAAcmF3LzFfYy50eHR1eAsAAQQAAAAABAAAAAABmQcAAQBB" +
		"RQMAAFVUBQABCB4ta1BLAQIUAxQACQBjAFSXmF3fbiN1cAEAAFQBAAALACMAAAAAAAAAAAC2gcsAAAByYXcvMV9zLnR4dHV4CwAB" +
		"BAAAAAAEAAAAAAGZBwABAEFFAwAAVVQFAAEIHi1rUEsFBgAAAAACAAIAuAAAAJ8CAAAAAA==",
	"zipcrypt": "" +
		"UEsDBBQACQAIAFSXmF0AAAAAAAAAAAAAAAALACAAcmF3LzFfYy50eHR1eAsAAQQAAAAABAAAAABVVA0ABwgeLWsIHi1rCB4ta8JX" +
		"pj2KqZR9H301VVmU3O7Lchg5h2EAnpUPL0rwGBALVv8XFfTtbms4nxB/W3juWm7mhyD0RO9Eu25lmgpd0N161vdmrtKEt1kPPn6A" +
		"pGCgI8MaGy5QSwcIHPuyHFUAAABLAAAAUEsDBBQACQAIAFSXmF0AAAAAAAAAAAAAAAALACAAcmF3LzFfcy50eHR1eAsAAQQAAAAA" +
		"BAAAAABVVA0ABwgeLWsIHi1rCB4ta/mX1tLh744pO6N5PgZRXYz3HfSSZSSxCd6DJYj3lOYvkQFLuGIN6FjWnO4GN3ViTrBEPk9Y" +
		"wssiLv/SGFBLBwjfbiN1PAAAAFQBAABQSwECFAMUAAkACABUl5hdHPuyHFUAAABLAAAACwAYAAAAAAAAAAAAtoEAAAAAcmF3LzFf" +
		"Yy50eHR1eAsAAQQAAAAABAAAAABVVAUAAQgeLWtQSwECFAMUAAkACABUl5hd324jdTwAAABUAQAACwAYAAAAAAAAAAAAtoGuAAAA" +
		"cmF3LzFfcy50eHR1eAsAAQQAAAAABAAAAABVVAUAAQgeLWtQSwUGAAAAAAIAAgCiAAAAQwEAAAAA",
}

func encryptedArchive(t testing.TB, name string) []byte {
	data, err := base64.StdEncoding.DecodeString(encryptedArchives[name])
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func readWith(data []byte, password string) (sessions []store.Session, skipped string, err error) {
	result, err := ReadProtected(context.Background(), bytes.NewReader(data), int64(len(data)), password, func(s store.Session) { sessions = append(sessions, s) })
	return sessions, result.FirstSkipReason, err
}

func TestReadWithPassword(t *testing.T) {
	for _, name := range []string{"aes128", "aes256", "stored"} {
		data := encryptedArchive(t, name)
		got, skipped, err := readWith(data, encryptedPassword)
		if err != nil || len(got) != 1 {
			t.Errorf("%s: %d sessions, %q, %v", name, len(got), skipped, err)
			continue
		}
		s := got[0]
		if s.URL != "http://a.test/login" || string(s.RequestBody) != "hello" || string(s.ResponseBody) != strings.Repeat("ab ", 100) {
			t.Errorf("%s: got %s, %q, %q", name, s.URL, s.RequestBody, s.ResponseBody)
		}
		if _, _, err := readWith(data, ""); !errors.Is(err, errNoPassword) {
			t.Errorf("%s without a password: %v", name, err)
		}
		if got, _, err := readWith(data, "wrong"); !errors.Is(err, errWrongPassword) || len(got) > 0 {
			t.Errorf("%s with a wrong password: %v", name, err)
		}
	}
	if _, _, err := readWith(encryptedArchive(t, "zipcrypt"), encryptedPassword); !errors.Is(err, errOldEncryption) {
		t.Errorf("the old encryption: %v", err)
	}
}

// Somebody without the password must not be able to change what is in there.
func TestChangedArchiveIsRefused(t *testing.T) {
	data := encryptedArchive(t, "stored")
	at := bytes.Index(data, []byte("raw/1_c.txt")) + 100 // in the middle of the content
	data[at] ^= 1
	if got, skipped, _ := readWith(data, encryptedPassword); len(got) > 0 || !strings.Contains(skipped, "damaged") {
		t.Errorf("%d sessions, %q", len(got), skipped)
	}
}

func FuzzReadWithPassword(f *testing.F) {
	for name := range encryptedArchives {
		f.Add(encryptedArchive(f, name))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, password := range []string{"", encryptedPassword} {
			readWith(data, password)
		}
	})
}
