package main

import (
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/icholy/digest"
)

const (
	deviceNS = "http://www.onvif.org/ver10/device/wsdl"
	mediaNS  = "http://www.onvif.org/ver10/media/wsdl"
	ptzNS    = "http://www.onvif.org/ver20/ptz/wsdl"
)

// DiscoverONVIF sends one WS-Discovery probe on the selected LAN. No login
// data is sent until the operator selects a specific device.
func (m *CCTVManager) DiscoverONVIF(subnet string) ([]LANDevice, error) {
	_, network, err := net.ParseCIDR(subnet)
	if err != nil {
		return nil, err
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	var local net.IP
	for _, a := range addrs {
		if ip, ok := a.(*net.IPNet); ok && ip.IP.To4() != nil && network.Contains(ip.IP) && !ip.IP.IsLoopback() {
			local = ip.IP
			break
		}
	}
	if local == nil {
		return nil, errors.New("select a local IPv4 interface")
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: local})
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	id := "urn:uuid:" + uuid.NewString()
	probe := `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:a="http://schemas.xmlsoap.org/ws/2004/08/addressing" xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery"><s:Header><a:MessageID>` + id + `</a:MessageID><a:To>urn:schemas-xmlsoap-org:ws:2005:04:discovery</a:To><a:Action>http://schemas.xmlsoap.org/ws/2005/04/discovery/Probe</a:Action></s:Header><s:Body><d:Probe><d:Types xmlns:n="http://www.onvif.org/ver10/network/wsdl">n:NetworkVideoTransmitter</d:Types></d:Probe></s:Body></s:Envelope>`
	if _, err = conn.WriteToUDP([]byte(probe), &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250), Port: 3702}); err != nil {
		return nil, err
	}
	if err = conn.SetReadDeadline(time.Now().Add(2500 * time.Millisecond)); err != nil {
		return nil, err
	}
	known := map[string]bool{}
	dvrs, err := m.ListDVRs()
	if err != nil {
		return nil, err
	}
	for _, d := range dvrs {
		known[fmt.Sprintf("%s:%d", d.Addr, d.Port)] = true
	}
	seen := map[string]bool{}
	var out []LANDevice
	buf := make([]byte, 65535)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			if e, ok := err.(net.Error); ok && e.Timeout() {
				return out, nil
			}
			return nil, err
		}
		if !network.Contains(from.IP) {
			continue
		}
		var reply struct {
			Relates   string   `xml:"Header>RelatesTo"`
			Addresses []string `xml:"Body>ProbeMatches>ProbeMatch>XAddrs"`
		}
		if xml.Unmarshal(buf[:n], &reply) != nil || reply.Relates != id {
			continue
		}
		for _, list := range reply.Addresses {
			for _, raw := range strings.Fields(list) {
				u, err := url.Parse(raw)
				if err != nil || u.Scheme != "http" || u.Hostname() != from.IP.String() {
					continue
				}
				port := 80
				if u.Port() != "" {
					port, err = strconv.Atoi(u.Port())
					if err != nil || port < 1 || port > 65535 {
						continue
					}
				}
				key := fmt.Sprintf("%s:%d", u.Hostname(), port)
				if !seen[key] {
					out = append(out, LANDevice{Addr: u.Hostname(), Port: port, Protocol: "onvif", Vendor: "ONVIF", AlreadyAdded: known[key]})
					seen[key] = true
				}
			}
		}
	}
}

type cameraSOAP struct {
	client     *http.Client
	dvr        DVRConfig
	media, ptz string
}

func camera(d DVRConfig) *cameraSOAP {
	return &cameraSOAP{dvr: d, client: &http.Client{
		Transport:     &digest.Transport{Username: d.Username, Password: d.Password},
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (c *cameraSOAP) call(path, ns, method, body string, out any) error {
	// ONVIF WS-Security UsernameToken, using a new nonce for each request.
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	created := time.Now().UTC().Format(time.RFC3339)
	sum := sha1.Sum(append(nonce, created+c.dvr.Password...))
	encode := base64.StdEncoding.EncodeToString
	envelope := fmt.Sprintf(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:t="http://www.onvif.org/ver10/schema" xmlns:m="%s"><s:Header>
<wsse:Security s:mustUnderstand="1" xmlns:wsse="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd" xmlns:wsu="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd"><wsse:UsernameToken>
<wsse:Username>%s</wsse:Username><wsse:Password Type="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-username-token-profile-1.0#PasswordDigest">%s</wsse:Password><wsse:Nonce EncodingType="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-soap-message-security-1.0#Base64Binary">%s</wsse:Nonce><wsu:Created>%s</wsu:Created></wsse:UsernameToken></wsse:Security>
</s:Header><s:Body><m:%s>%s</m:%s></s:Body></s:Envelope>`, ns, html.EscapeString(c.dvr.Username), encode(sum[:]), encode(nonce), created, method, body, method)
	endpoint := url.URL{Scheme: "http", Host: net.JoinHostPort(c.dvr.Addr, strconv.Itoa(c.dvr.Port)), Path: path}
	response, err := c.client.Post(endpoint.String(), `application/soap+xml; charset=utf-8; action="`+ns+"/"+method+`"`, strings.NewReader(envelope))
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return fmt.Errorf("ONVIF %s: HTTP %d", method, response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return err
	}
	var fault struct {
		Fault *struct{} `xml:"Body>Fault"`
	}
	if xml.Unmarshal(data, &fault) != nil || fault.Fault != nil {
		return fmt.Errorf("ONVIF %s failed", method)
	}
	if out != nil {
		return xml.Unmarshal(data, out)
	}
	return nil
}

func (c *cameraSOAP) services() {
	c.media, c.ptz = "/onvif/media_service", "/onvif/ptz_service"
	var caps struct {
		Media string `xml:"Body>GetCapabilitiesResponse>Capabilities>Media>XAddr"`
		PTZ   string `xml:"Body>GetCapabilitiesResponse>Capabilities>PTZ>XAddr"`
	}
	if c.call("/onvif/device_service", deviceNS, "GetCapabilities", "<m:Category>All</m:Category>", &caps) == nil {
		// Only take paths from the camera. Never redirect credentials to another host.
		if u, e := url.Parse(caps.Media); e == nil && strings.HasPrefix(u.Path, "/") {
			c.media = u.Path
		}
		if u, e := url.Parse(caps.PTZ); e == nil && strings.HasPrefix(u.Path, "/") {
			c.ptz = u.Path
		}
	}
}

type cameraProfile struct {
	Token    string `xml:"token,attr"`
	Name     string
	Encoding string `xml:"VideoEncoderConfiguration>Encoding"`
	Width    int    `xml:"VideoEncoderConfiguration>Resolution>Width"`
	Height   int    `xml:"VideoEncoderConfiguration>Resolution>Height"`
}

func (m *CCTVManager) discoverONVIFProfiles(d DVRConfig) ([]ChannelConfig, error) {
	c := camera(d)
	c.services()
	var r struct {
		Profiles []cameraProfile `xml:"Body>GetProfilesResponse>Profiles"`
	}
	if err := c.call(c.media, mediaNS, "GetProfiles", "", &r); err != nil {
		return nil, err
	}
	tx, err := m.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// Retain preferences and channel numbers when a profile disappears temporarily.
	if _, err = tx.Exec("UPDATE camera_profiles SET present=0 WHERE dvr_id=?", d.ID); err != nil {
		return nil, err
	}
	var channels []ChannelConfig
	for _, p := range r.Profiles {
		if p.Token == "" || !strings.EqualFold(p.Encoding, "H264") {
			continue
		}
		var num int
		err = tx.QueryRow(`INSERT INTO camera_profiles(dvr_id,token,ch_num)
            VALUES(?,?,(SELECT COALESCE(MAX(ch_num),0)+1 FROM camera_profiles WHERE dvr_id=?))
            ON CONFLICT(dvr_id,token) DO UPDATE SET present=1 RETURNING ch_num`, d.ID, p.Token, d.ID).Scan(&num)
		if err != nil {
			return nil, err
		}
		name := p.Name
		if name == "" {
			name = p.Token
		}
		channels = append(channels, ChannelConfig{DVRID: d.ID, ChNum: num, Name: name, Order: num - 1, Width: p.Width, Height: p.Height, Enabled: true})
	}
	if len(channels) == 0 {
		return nil, errors.New("ONVIF: no H.264 profiles")
	}
	return channels, tx.Commit()
}

func (m *CCTVManager) profile(d DVRConfig, num int) (*cameraSOAP, string, error) {
	var token string
	if d.Protocol != "onvif" {
		return nil, "", errors.New("not an ONVIF camera")
	}
	if err := m.db.QueryRow("SELECT token FROM camera_profiles WHERE dvr_id=? AND ch_num=? AND present=1", d.ID, num).Scan(&token); err != nil {
		return nil, "", err
	}
	c := camera(d)
	c.services()
	return c, "<m:ProfileToken>" + html.EscapeString(token) + "</m:ProfileToken>", nil
}

func (m *CCTVManager) onvifStream(d DVRConfig, num int) (string, error) {
	c, token, err := m.profile(d, num)
	if err != nil {
		return "", err
	}
	var r struct {
		URI string `xml:"Body>GetStreamUriResponse>MediaUri>Uri"`
	}
	setup := "<m:StreamSetup><t:Stream>RTP-Unicast</t:Stream><t:Transport><t:Protocol>RTSP</t:Protocol></t:Transport></m:StreamSetup>"
	if err = c.call(c.media, mediaNS, "GetStreamUri", setup+token, &r); err != nil {
		return "", err
	}
	u, err := url.Parse(r.URI)
	if err != nil || u.Scheme != "rtsp" || u.Hostname() == "" {
		return "", errors.New("invalid ONVIF RTSP address")
	}
	port := u.Port()
	if port == "" {
		port = "554"
	}
	u.Host = net.JoinHostPort(d.Addr, port)
	u.User = url.UserPassword(d.Username, d.Password)
	return u.String(), nil
}

// PTZ performs a bounded step. The camera timeout limits movement even if
// the viewer disconnects before a subsequent Stop request.
func (m *CCTVManager) PTZ(id int64, num int, direction string) error {
	velocities := map[string][3]string{"left": {"-0.5", "0", "0"}, "right": {"0.5", "0", "0"}, "up": {"0", "0.5", "0"}, "down": {"0", "-0.5", "0"}, "in": {"0", "0", "0.5"}, "out": {"0", "0", "-0.5"}, "stop": {}}
	v, ok := velocities[direction]
	if !ok {
		return errors.New("unknown PTZ action")
	}
	d, err := m.getDVR(id)
	if err != nil {
		return err
	}
	c, token, err := m.profile(d, num)
	if err != nil {
		return err
	}
	if direction == "stop" {
		return c.call(c.ptz, ptzNS, "Stop", token+"<m:PanTilt>true</m:PanTilt><m:Zoom>true</m:Zoom>", nil)
	}
	velocity := fmt.Sprintf(`<t:PanTilt x="%s" y="%s"/>`, v[0], v[1])
	if direction == "in" || direction == "out" {
		velocity = fmt.Sprintf(`<t:Zoom x="%s"/>`, v[2])
	}
	return c.call(c.ptz, ptzNS, "ContinuousMove", token+"<m:Velocity>"+velocity+"</m:Velocity><m:Timeout>PT0.35S</m:Timeout>", nil)
}
