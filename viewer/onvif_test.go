package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestONVIFProfileStreamAndPTZ(t *testing.T) {
	m := newTestCCTVManager(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		text := string(b)
		if !strings.Contains(text, "PasswordDigest") || strings.Contains(text, "test-password") {
			t.Error("expected WS-Security digest")
		}
		var result string
		switch {
		case strings.Contains(text, "<m:GetCapabilities>"):
			result = `<GetCapabilitiesResponse><Capabilities><Media><XAddr>http://example.invalid/media</XAddr></Media><PTZ><XAddr>http://example.invalid/ptz</XAddr></PTZ></Capabilities></GetCapabilitiesResponse>`
		case strings.Contains(text, "<m:GetProfiles>"):
			if r.URL.Path != "/media" {
				t.Error("media endpoint")
			}
			result = `<GetProfilesResponse><Profiles token="one&amp;two"><Name>Front</Name><VideoEncoderConfiguration token="encoder"><Encoding>H264</Encoding><Resolution><Width>640</Width><Height>360</Height></Resolution></VideoEncoderConfiguration></Profiles><Profiles token="other"><VideoEncoderConfiguration><Encoding>H265</Encoding></VideoEncoderConfiguration></Profiles></GetProfilesResponse>`
		case strings.Contains(text, "<m:GetStreamUri>"):
			if !strings.Contains(text, "one&amp;two") {
				t.Error("wrong profile token")
			}
			result = `<GetStreamUriResponse><MediaUri><Uri>rtsp://bad:secret@example.invalid:8554/live?id=3</Uri></MediaUri></GetStreamUriResponse>`
		case strings.Contains(text, "<m:ContinuousMove>"):
			if r.URL.Path != "/ptz" || !strings.Contains(text, "PT0.35S") || !strings.Contains(text, `x="-0.5"`) {
				t.Error("bad PTZ request")
			}
			result = "<ContinuousMoveResponse/>"
		case strings.Contains(text, "<m:Stop>"):
			result = "<StopResponse/>"
		default:
			t.Error("unknown SOAP action")
		}
		fmt.Fprintf(w, "<Envelope><Body>%s</Body></Envelope>", result)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	d, err := m.AddDVR("cam", u.Hostname(), port, "", 0, "alice", "test-password", "onvif")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.db.Exec("INSERT INTO channels(dvr_id,ch_num,name,display_order) VALUES(?,9,'previous protocol',9)", d.ID); err != nil {
		t.Fatal(err)
	}
	channels, err := m.DiscoverChannels(d.ID)
	if err != nil || len(channels) != 1 || channels[0].Width != 640 {
		t.Fatalf("profiles: %+v %v", channels, err)
	}
	if err = m.UpdateChannel(channels[0].ID, "renamed", 5, false); err != nil {
		t.Fatal(err)
	}
	channels, err = m.DiscoverChannels(d.ID)
	if err != nil || len(channels) != 1 || channels[0].Name != "renamed" || channels[0].Enabled {
		t.Fatalf("lost channel preferences: %+v %v", channels, err)
	}
	uri, err := m.onvifStream(d, 1)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := url.Parse(uri)
	if err != nil || stream.Hostname() != u.Hostname() || stream.Port() != "8554" || stream.RequestURI() != "/live?id=3" || stream.User.Username() != "alice" {
		t.Error("stream URI was not scoped to camera")
	}
	for _, dir := range []string{"left", "stop"} {
		if err = m.PTZ(d.ID, 1, dir); err != nil {
			t.Fatal(err)
		}
	}
	if m.PTZ(d.ID, 1, "invalid") == nil {
		t.Fatal("unknown direction accepted")
	}
}
