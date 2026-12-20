package transport

import (
	"bytes"
	"testing"
)

func FuzzParseCookies(fuzz *testing.F) {
	seeds := [][]byte{
		[]byte("# Netscape HTTP Cookie File\n#HttpOnly_.example.com\tTRUE\t/\tTRUE\t1893456000\tsession\tabc\n"),
		[]byte(`{"schema_version":1,"cookies":[{"name":"sid","value":"1","domain":".example.com","path":"/"}]}`),
		[]byte("invalid\tline\n"),
		[]byte("{\"schema_version\":999}"),
		[]byte(""),
	}
	for _, seed := range seeds {
		fuzz.Add(seed)
	}
	fuzz.Fuzz(func(test *testing.T, data []byte) {
		if len(data) > 256<<10 {
			return
		}
		_, _ = ImportNetscape(bytes.NewReader(data))
		_, _ = ImportJSON(bytes.NewReader(data))
	})
}
