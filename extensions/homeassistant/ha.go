package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // not every computer has the zones installed

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const requestTimeout = 3 * time.Second

var (
	errOffline   = errors.New("Home Assistant 暂时无法连接")
	errAuth      = errors.New("需要在「接入」重新授权")
	errForbidden = fmt.Errorf("%w", errAuth)
	errMissing   = errors.New("实体暂无数据")
	errRejected  = errors.New("Home Assistant 拒绝了请求")
)

type haClient struct {
	base             *url.URL
	token            string
	http             *http.Client
	subscribeTimeout time.Duration
}

func newHA(base *url.URL, token string) *haClient {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &haClient{
		base: base, token: token, subscribeTimeout: requestTimeout,
		http: &http.Client{
			Transport:     transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (h *haClient) request(ctx context.Context, method, path string, body, result any) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			return errRejected
		}
	}
	u := *h.base
	u.Path = path
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(data))
	if err != nil {
		return errOffline
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := h.http.Do(req)
	if err != nil {
		return errOffline
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return errAuth
	case http.StatusForbidden:
		return errForbidden
	case http.StatusNotFound:
		return errMissing
	case http.StatusOK:
		if result == nil {
			return nil
		}
	default:
		return errRejected
	}
	const maxStateBody = 256 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxStateBody+1))
	if err != nil || len(raw) > maxStateBody || json.Unmarshal(raw, result) != nil {
		return errRejected
	}
	return nil
}

type haState struct {
	ID         string          `json:"entity_id"`
	Value      string          `json:"state"`
	Updated    time.Time       `json:"last_updated"`
	Attributes stateAttributes `json:"attributes,omitzero"`
	Context    struct {
		ID string `json:"id"`
	} `json:"context"`
}

type displayPrecision int

const maxDisplayPrecision = 12

func (p *displayPrecision) UnmarshalJSON(raw []byte) error {
	digits, err := strconv.Atoi(string(raw))
	if err != nil || digits < 0 || digits > maxDisplayPrecision {
		*p = -1
	} else {
		*p = displayPrecision(digits)
	}
	return nil
}

type sensorDisplayOptions struct {
	Display   *displayPrecision `json:"display_precision,omitempty"`
	Suggested *displayPrecision `json:"suggested_display_precision,omitempty"`
}

type stateAttributes struct {
	sensorDisplayOptions
	Class string  `json:"device_class,omitempty"`
	Date  dataDay `json:"date,omitempty"`
}

// dataDay is the calendar day a daily figure counts ("2006-01-02"). The
// attribute belongs to the integration: anything else it writes there is "".
type dataDay string

func (d *dataDay) UnmarshalJSON(raw []byte) error {
	*d = ""
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return nil
	}
	if _, err := time.Parse(time.DateOnly, text); err == nil {
		*d = dataDay(text)
	}
	return nil
}

// dailyEnergy reports a day-total energy sensor whose date attribute names
// the calendar day the reading belongs to.
func (s haState) dailyEnergy() bool {
	return s.Attributes.Class == "energy" && s.Attributes.Date != ""
}

// pending reports a day's meter total that has not come in: such a sensor
// moves on to a finished day with 0 the next morning and writes the total
// later that day. The 0 of a day still running, and one written again after
// the next day, are readings. Days are those of zone, Home Assistant's own.
func (s haState) pending(zone *time.Location) bool {
	if !s.dailyEnergy() {
		return false
	}
	if v, ok := metricNumber(s.Value); !ok || v != 0 {
		return false
	}
	day, err := time.ParseInLocation(time.DateOnly, string(s.Attributes.Date), zone)
	return err == nil && !s.Updated.Before(day.AddDate(0, 0, 1)) && s.Updated.Before(day.AddDate(0, 0, 2))
}

type registryEntry struct {
	Options struct {
		Sensor sensorDisplayOptions `json:"sensor"`
	} `json:"options"`
}

// zone is the time zone Home Assistant counts its days in, nil when it names
// none that is known. Only a lost connection or an unauthorised token is an
// error: the readings are worth having without it, including when a gateway
// refuses /api/config with 403.
func (h *haClient) zone(ctx context.Context) (*time.Location, error) {
	var config struct {
		Zone string `json:"time_zone"`
	}
	err := h.request(ctx, http.MethodGet, "/api/config", nil, &config)
	if errors.Is(err, errForbidden) {
		return nil, nil
	}
	if errors.Is(err, errAuth) || errors.Is(err, errOffline) {
		return nil, err
	}
	if err != nil || config.Zone == "" || strings.EqualFold(config.Zone, "local") {
		return nil, nil
	}
	zone, err := time.LoadLocation(config.Zone)
	if err != nil {
		return nil, nil
	}
	return zone, nil
}

func (h *haClient) state(ctx context.Context, id string) (haState, error) {
	var s haState
	if err := h.request(ctx, http.MethodGet, "/api/states/"+id, nil, &s); err != nil {
		return s, err
	}
	if s.ID != id || s.Updated.IsZero() {
		return haState{}, errRejected
	}
	return s, nil
}

func (h *haClient) apply(ctx context.Context, effects []effect, isScene bool) error {
	if isScene {
		targets := make(map[string]string, len(effects))
		for _, item := range effects {
			targets[item.Entity] = item.State
		}
		return h.request(ctx, http.MethodPost, "/api/services/scene/apply",
			map[string]any{"entities": targets}, nil)
	}
	item := effects[0]
	domain, _, _ := strings.Cut(item.Entity, ".")
	return h.request(ctx, http.MethodPost, "/api/services/"+domain+"/turn_"+item.State,
		map[string]string{"entity_id": item.Entity}, nil)
}

type wsFrame struct {
	ID      int             `json:"id"`
	Type    string          `json:"type"`
	Success bool            `json:"success"`
	Result  json.RawMessage `json:"result,omitempty"`
	Event   struct {
		Type  string    `json:"event_type"`
		Fired time.Time `json:"time_fired"`
		Data  struct {
			ID    string   `json:"entity_id"`
			State *haState `json:"new_state"`
		} `json:"data"`
	} `json:"event"`
}

const (
	stateSubscription     = 1
	sensorRegistryRequest = 2
)

func (h *haClient) subscribe(ctx context.Context) (*websocket.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, h.subscribeTimeout)
	defer cancel()
	u := *h.base
	u.Path = "/api/websocket"
	conn, resp, err := websocket.Dial(ctx, u.String(), &websocket.DialOptions{HTTPClient: h.http})
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return nil, errAuth
		}
		return nil, errOffline
	}
	if err := h.handshake(ctx, conn); err != nil {
		conn.CloseNow()
		return nil, err
	}
	return conn, nil
}

func (h *haClient) handshake(ctx context.Context, conn *websocket.Conn) error {
	conn.SetReadLimit(1 << 20)
	var message wsFrame
	if err := wsjson.Read(ctx, conn, &message); err != nil || message.Type != "auth_required" {
		return errOffline
	}
	if err := wsjson.Write(ctx, conn, map[string]string{"type": "auth", "access_token": h.token}); err != nil {
		return errOffline
	}
	if err := wsjson.Read(ctx, conn, &message); err != nil {
		return errOffline
	}
	if message.Type == "auth_invalid" {
		return errAuth
	}
	if message.Type != "auth_ok" {
		return errOffline
	}
	if err := wsjson.Write(ctx, conn, map[string]any{
		"id": stateSubscription, "type": "subscribe_events", "event_type": "state_changed",
	}); err != nil {
		return errOffline
	}
	message = wsFrame{}
	if err := wsjson.Read(ctx, conn, &message); err != nil ||
		message.ID != stateSubscription || message.Type != "result" || !message.Success {
		return errOffline
	}
	return nil
}
