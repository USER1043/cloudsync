package gdrive

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

func TestChanges(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("pageToken") {
		case "1":
			fmt.Fprintf(w, `{"nextPageToken":"2","changes":[
				{"fileId":"a","file":{"name":"a.txt","mimeType":"text/plain","md5Checksum":"m","parents":["p"]}},
				{"fileId":"d","file":{"name":"Dir","mimeType":%q,"parents":["p"]}},
				{"changeType":"drive"}]}`, folderMime)
		case "2":
			fmt.Fprint(w, `{"newStartPageToken":"3","changes":[
				{"fileId":"b","removed":true},
				{"fileId":"c","file":{"name":"c.txt","mimeType":"text/plain","trashed":true}},
				{"fileId":"g","file":{"name":"Doc","mimeType":"application/vnd.google-apps.document","parents":["p"]}}]}`)
		default:
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"code":400,"message":"Invalid Value"}}`)
		}
	}))
	defer ts.Close()
	ctx := context.Background()
	srv, err := drive.NewService(ctx, option.WithHTTPClient(ts.Client()), option.WithEndpoint(ts.URL+"/"))
	if err != nil {
		t.Fatal(err)
	}
	c := &Client{srv: srv}

	list, next, more, err := c.Changes(ctx, "1")
	want := []Change{{ID: "a", Name: "a.txt", MD5: "m", Parents: []string{"p"}}, {ID: "d", Folder: true, Name: "Dir", Parents: []string{"p"}}}
	if err != nil || next != "2" || !more || !reflect.DeepEqual(list, want) {
		t.Errorf("page 1: %+v, %q, %v, %v", list, next, more, err)
	}
	list, next, more, err = c.Changes(ctx, next)
	want = []Change{{ID: "b", Gone: true}, {ID: "c", Gone: true, Name: "c.txt"}, {ID: "g", Native: true, Name: "Doc", Parents: []string{"p"}}}
	if err != nil || next != "3" || more || !reflect.DeepEqual(list, want) {
		t.Errorf("page 2: %+v, %q, %v, %v", list, next, more, err)
	}
	if _, _, _, err = c.Changes(ctx, "old"); !TokenExpired(err) {
		t.Errorf("a refused token gave %v", err)
	}
	ts.Close()
	if _, _, _, err = c.Changes(ctx, "1"); err == nil || TokenExpired(err) {
		t.Errorf("no connection gave %v", err)
	}
}
