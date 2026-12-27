package httpx

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecodeSingleJSON(t *testing.T) {
	for _, tc := range []struct {
		body  string
		valid bool
	}{
		{"{\"id\":1} \n", true},
		{"", false},
		{"{} {}", false},
		{"{} null", false},
		{"{} trailing", false},
		{"{}" + strings.Repeat(" ", 1<<20), false},
	} {
		req := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		var got struct{ ID int }
		err := Decode(httptest.NewRecorder(), req, &got)
		if (err == nil) != tc.valid || tc.valid && got.ID != 1 {
			t.Errorf("Decode(%.20q) = %+v, %v", tc.body, got, err)
		}
	}
}
