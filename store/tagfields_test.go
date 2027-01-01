package store

import "testing"

func TestSetTagFields(t *testing.T) {
	var v Video
	setTagFields(&v, "holiday\x1factor:Ann\x1fShow:Law: Order\x1fshow:Other\x1fseason:2\x1ftype:TV\x1factor:Bob\x1fcolor:red\x1fgenre:Drama\x1fstudio:S\x1fchannel:C")
	want := Video{ShowName: "Law: Order", Actors: "Ann, Bob", VideoType: "TV", ColorLabel: "red", Genre: "Drama", Studio: "S", Channel: "C"}
	if v != want {
		t.Errorf("got %+v", v)
	}
	v = Video{}
	if setTagFields(&v, ""); v != (Video{}) {
		t.Errorf("no tags: %+v", v)
	}
}
