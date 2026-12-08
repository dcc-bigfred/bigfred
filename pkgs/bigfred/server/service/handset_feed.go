package service

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/cmd"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/protocol"
)

const (
	// handsetFeedInterval bounds how often one station's lists are rebuilt.
	handsetFeedInterval = 500 * time.Millisecond
	// handsetFeedSweep catches what nobody announces: a session that expired in
	// Redis, or a dcc-bus that died.
	handsetFeedSweep = 15 * time.Second

	eventHandsetsChanged   = "remote.handsetsChanged"
	eventMyHandsetsChanged = "remote.myHandsetsChanged"
)

// HandsetLister is what the feed reads; *cmd.Remote implements it.
type HandsetLister interface {
	ListStationHandsets(ctx context.Context, layoutID, csID uint) ([]cmd.Handset, error)
	MyHandsets(ctx context.Context, layoutID, csID, userID uint, station []cmd.Handset) (cmd.MyHandsets, error)
	StationIDs(ctx context.Context, layoutID uint) ([]uint, error)
}

// HandsetAudience is who the feed talks to; *ws.Hub implements it.
type HandsetAudience interface {
	OnlineUserIDs(layoutID uint) []uint
	LayoutIDsWithOnlineUsers() []uint
	BroadcastToLayoutAdmins(layoutID uint, eventType string, payload any)
	BroadcastToUserInLayout(layoutID, userID uint, eventType string, payload any)
}

type stationRef struct{ layoutID, csID uint }

// audienceRef is one receiver of a station's lists; userID 0 is the admins.
type audienceRef struct {
	stationRef
	userID uint
}

// HandsetFeed keeps the handset lists of open web pages current. REST gives a
// page its first state; after that each change sends the whole list of a station,
// so a lost frame is repaired by the next one.
type HandsetFeed struct {
	handsets HandsetLister
	hub      HandsetAudience
	log      *logrus.Logger

	mu    sync.Mutex
	dirty map[stationRef]struct{}

	// sent is the last state per receiver, owned by Run.
	sent map[audienceRef]string
}

// NewHandsetFeed returns a feed; call Run to start it.
func NewHandsetFeed(handsets HandsetLister, hub HandsetAudience, log *logrus.Logger) *HandsetFeed {
	return &HandsetFeed{
		handsets: handsets,
		hub:      hub,
		log:      log,
		dirty:    make(map[stationRef]struct{}),
		sent:     make(map[audienceRef]string),
	}
}

// Notify marks a station's lists as changed. It never blocks.
func (f *HandsetFeed) Notify(layoutID, csID uint) {
	f.mu.Lock()
	f.dirty[stationRef{layoutID, csID}] = struct{}{}
	f.mu.Unlock()
}

// Run sends changes until ctx ends.
func (f *HandsetFeed) Run(ctx context.Context) {
	flush := time.NewTicker(handsetFeedInterval)
	defer flush.Stop()
	sweep := time.NewTicker(handsetFeedSweep)
	defer sweep.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sweep.C:
			f.notifyAll(ctx)
		case <-flush.C:
			f.flush(ctx)
		}
	}
}

func (f *HandsetFeed) notifyAll(ctx context.Context) {
	for _, layoutID := range f.hub.LayoutIDsWithOnlineUsers() {
		ids, err := f.handsets.StationIDs(ctx, layoutID)
		if err != nil {
			f.log.WithError(err).WithField("layoutId", layoutID).Warn("handset feed: stations")
			continue
		}
		for _, csID := range ids {
			f.Notify(layoutID, csID)
		}
	}
}

func (f *HandsetFeed) flush(ctx context.Context) {
	f.mu.Lock()
	dirty := f.dirty
	f.dirty = make(map[stationRef]struct{})
	f.mu.Unlock()
	for station := range dirty {
		if err := f.send(ctx, station); err != nil {
			f.log.WithError(err).WithFields(logrus.Fields{
				"layoutId":         station.layoutID,
				"commandStationId": station.csID,
			}).Warn("handset feed: build")
		}
	}
}

func (f *HandsetFeed) send(ctx context.Context, station stationRef) error {
	users := f.hub.OnlineUserIDs(station.layoutID)
	f.forgetOffline(station, users)
	if len(users) == 0 {
		return nil
	}
	all, err := f.handsets.ListStationHandsets(ctx, station.layoutID, station.csID)
	if err != nil {
		return err
	}
	if f.changed(audienceRef{station, 0}, all, nil) {
		f.hub.BroadcastToLayoutAdmins(station.layoutID, eventHandsetsChanged,
			protocol.RemoteHandsetsChanged{CommandStationID: station.csID, Handsets: all})
	}
	for _, userID := range users {
		mine, err := f.handsets.MyHandsets(ctx, station.layoutID, station.csID, userID, all)
		if err != nil {
			return err
		}
		view := protocol.ToMyHandsets(mine)
		if f.changed(audienceRef{station, userID}, view.Handsets, view.PendingPairing) {
			f.hub.BroadcastToUserInLayout(station.layoutID, userID, eventMyHandsetsChanged,
				protocol.MyHandsetsChanged{CommandStationID: station.csID, MyHandsets: view})
		}
	}
	return nil
}

// changed reports whether to differs from what was sent last, apart from the
// times that move with every packet of an active handset.
func (f *HandsetFeed) changed(to audienceRef, handsets []cmd.Handset, pending *protocol.RemotePendingPairing) bool {
	stable := make([]cmd.Handset, len(handsets))
	for i, h := range handsets {
		h.ExpiresAt = 0
		if h.Online {
			h.LastSeenAt = 0
		}
		if h.Ping != nil {
			ping := *h.Ping
			ping.At, ping.LastReplyAt = 0, min(ping.LastReplyAt, 1)
			h.Ping = &ping
		}
		stable[i] = h
	}
	raw, err := json.Marshal(struct {
		Handsets []cmd.Handset
		Pending  *protocol.RemotePendingPairing
	}{stable, pending})
	if err != nil {
		return true
	}
	if f.sent[to] == string(raw) {
		return false
	}
	f.sent[to] = string(raw)
	return true
}

// forgetOffline drops the state of receivers that left, so they get the current
// list on the first change after they return.
func (f *HandsetFeed) forgetOffline(station stationRef, online []uint) {
	here := make(map[uint]struct{}, len(online))
	for _, id := range online {
		here[id] = struct{}{}
	}
	for to := range f.sent {
		if to.stationRef != station {
			continue
		}
		_, present := here[to.userID]
		if len(online) == 0 || (to.userID != 0 && !present) {
			delete(f.sent, to)
		}
	}
}
