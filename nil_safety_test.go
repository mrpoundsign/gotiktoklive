package gotiktoklive

import (
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"reflect"
	"strings"
	"sync"
	"testing"

	pb "github.com/mrpoundsign/gotiktoklive/proto"
	"go.uber.org/ratelimit"
	"google.golang.org/protobuf/proto"
)

type nilSafetyRoundTripFunc func(*http.Request) (*http.Response, error)

func (f nilSafetyRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestLiveCloseNilWSS(t *testing.T) {
	tt := &TikTok{
		mu: &sync.Mutex{},
	}
	l := tt.newLive("123")
	if tt.streams != 1 {
		t.Fatalf("tt.streams = %d, want 1", tt.streams)
	}

	l.Close()
	if tt.streams != 0 {
		t.Fatalf("tt.streams after Close() = %d, want 0", tt.streams)
	}
}

func TestToUserAvatarLargeWithNilAvatarJpg(t *testing.T) {
	got := toUser(&pb.User{
		Id:          123,
		Nickname:    "Avatar Test",
		AvatarLarge: &pb.Image{UrlList: []string{"https://example.com/a.jpg"}},
	})
	if got == nil {
		t.Fatal("toUser() returned nil")
	}
	want := []string{"https://example.com/a.jpg"}
	if got.ProfilePicture == nil || !reflect.DeepEqual(got.ProfilePicture.Urls, want) {
		t.Fatalf("ProfilePicture = %+v, want Urls=%v", got.ProfilePicture, want)
	}
}

func TestToUserAvatarFallbackPreference(t *testing.T) {
	tests := []struct {
		name string
		user *pb.User
		want []string
	}{
		{
			name: "prefers AvatarLarge when all fields present",
			user: &pb.User{
				AvatarLarge:  &pb.Image{UrlList: []string{"  ", "https://example.com/large.webp  "}},
				AvatarJpg:    &pb.Image{UrlList: []string{"https://example.com/jpg.jpg"}},
				AvatarMedium: &pb.Image{UrlList: []string{"https://example.com/medium.webp"}},
				AvatarThumb:  &pb.Image{UrlList: []string{"https://example.com/thumb.webp"}},
			},
			want: []string{"https://example.com/large.webp"},
		},
		{
			name: "falls back to AvatarJpg when AvatarLarge is empty or whitespace",
			user: &pb.User{
				AvatarLarge:  &pb.Image{UrlList: []string{"", "   "}},
				AvatarJpg:    &pb.Image{UrlList: []string{"https://example.com/jpg.jpg"}},
				AvatarMedium: &pb.Image{UrlList: []string{"https://example.com/medium.webp"}},
				AvatarThumb:  &pb.Image{UrlList: []string{"https://example.com/thumb.webp"}},
			},
			want: []string{"https://example.com/jpg.jpg"},
		},
		{
			name: "falls back to AvatarMedium when AvatarLarge and AvatarJpg are nil",
			user: &pb.User{
				AvatarMedium: &pb.Image{UrlList: []string{"https://example.com/medium.webp"}},
				AvatarThumb:  &pb.Image{UrlList: []string{"https://example.com/thumb.webp"}},
			},
			want: []string{"https://example.com/medium.webp"},
		},
		{
			name: "falls back to AvatarThumb when only AvatarThumb is set",
			user: &pb.User{
				AvatarThumb: &pb.Image{UrlList: []string{"https://example.com/thumb.webp"}},
			},
			want: []string{"https://example.com/thumb.webp"},
		},
		{
			name: "nil ProfilePicture when all avatar fields are nil or empty",
			user: &pb.User{
				AvatarLarge:  &pb.Image{},
				AvatarJpg:    &pb.Image{UrlList: []string{""}},
				AvatarMedium: nil,
				AvatarThumb:  &pb.Image{UrlList: []string{"\t"}},
			},
			want: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := toUser(tc.user)
			if tc.want == nil {
				if got.ProfilePicture != nil {
					t.Fatalf("ProfilePicture = %+v, want nil", got.ProfilePicture)
				}
				return
			}
			if got.ProfilePicture == nil || !reflect.DeepEqual(got.ProfilePicture.Urls, tc.want) {
				t.Fatalf("ProfilePicture = %+v, want Urls=%v", got.ProfilePicture, tc.want)
			}
		})
	}
}

func TestIsLiveNilLiveRoomUser(t *testing.T) {
	tt := &TikTok{mu: &sync.Mutex{}}
	alive, err := tt.IsLive(LiveRoomUserInfo{})
	if !errors.Is(err, ErrUserOffline) {
		t.Fatalf("IsLive() error = %v, want ErrUserOffline", err)
	}
	if alive {
		t.Fatal("IsLive() = true, want false")
	}
}

func TestGetUserInfoNilLiveRoomUser(t *testing.T) {
	jar, _ := cookiejar.New(nil)
	tt := &TikTok{
		c: &http.Client{
			Jar: jar,
			Transport: nilSafetyRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				html := `<html><body><script id="SIGI_STATE" type="application/json">{"liveRoom":{"liveRoomUserInfo":{"liveRoom":{"status":4}}}}</script></body></html>`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(html)),
				}, nil
			}),
		},
		mu:           &sync.Mutex{},
		infoHandler:  func(...interface{}) {},
		warnHandler:  func(...interface{}) {},
		debugHandler: func(...interface{}) {},
		errHandler:   func(...interface{}) {},
		limiter:      ratelimit.NewUnlimited(),
	}

	_, err := tt.GetUserInfo("tester")
	if !errors.Is(err, ErrUserInfoNotFound) {
		t.Fatalf("GetUserInfo() error = %v, want ErrUserInfoNotFound", err)
	}
}

func TestParseMsgNilSubmessages(t *testing.T) {
	tests := []struct {
		name   string
		method string
		msg    proto.Message
	}{
		{
			name:   "WebcastGiftMessage with nil Gift, UserGiftReciever, Common",
			method: "WebcastGiftMessage",
			msg:    &pb.WebcastGiftMessage{GiftId: 1},
		},
		{
			name:   "WebcastGiftMessage with Gift having nil Icon, Image, PreviewImage",
			method: "WebcastGiftMessage",
			msg: &pb.WebcastGiftMessage{
				GiftId: 2,
				Gift:   &pb.GiftStruct{Id: 2, Name: "NoArt"},
			},
		},
		{
			name:   "WebcastQuestionNewMessage with nil Details, Common",
			method: "WebcastQuestionNewMessage",
			msg:    &pb.WebcastQuestionNewMessage{},
		},
		{
			name:   "WebcastLiveGameIntroMessage with nil GameText, Common",
			method: "WebcastLiveGameIntroMessage",
			msg:    &pb.WebcastLiveGameIntroMessage{},
		},
		{
			name:   "WebcastLikeMessage with nil Common",
			method: "WebcastLikeMessage",
			msg:    &pb.WebcastLikeMessage{Count: 5, Total: 10},
		},
		{
			name:   "WebcastRoomMessage with nil Common",
			method: "WebcastRoomMessage",
			msg:    &pb.WebcastRoomMessage{},
		},
		{
			name:   "WebcastRoomMessage with nil DisplayText",
			method: "WebcastRoomMessage",
			msg:    &pb.WebcastRoomMessage{Common: &pb.Common{MsgId: 950001}},
		},
		{
			name:   "WebcastSocialMessage with nil Common",
			method: "WebcastSocialMessage",
			msg:    &pb.WebcastSocialMessage{},
		},
		{
			name:   "WebcastSocialMessage with nil DisplayText",
			method: "WebcastSocialMessage",
			msg:    &pb.WebcastSocialMessage{Common: &pb.Common{MsgId: 950002}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := proto.Marshal(tc.msg)
			if err != nil {
				t.Fatalf("proto.Marshal(%T): %v", tc.msg, err)
			}
			ev, err := parseMsg(&pb.WebcastResponse_Message{
				Method:  tc.method,
				Payload: payload,
			}, func(...interface{}) {}, func(...interface{}) {}, false)
			if err != nil {
				t.Fatalf("parseMsg(%s) error = %v", tc.method, err)
			}
			if ev == nil {
				t.Fatalf("parseMsg(%s) returned nil event", tc.method)
			}
			if gEv, ok := ev.(GiftEvent); ok {
				if gEv.IconURLs != nil || gEv.ImageURLs != nil {
					t.Fatalf("parseMsg(%s) IconURLs=%v ImageURLs=%v, want nil", tc.method, gEv.IconURLs, gEv.ImageURLs)
				}
			}
		})
	}
}

func TestParseMsgRecoverPanic(t *testing.T) {
	ev, err := parseMsg(nil, func(...interface{}) {}, func(...interface{}) {}, false)
	if ev != nil {
		t.Fatalf("parseMsg(nil) event = %+v, want nil", ev)
	}
	if err == nil || !strings.Contains(err.Error(), "recovered from panic") {
		t.Fatalf("parseMsg(nil) err = %v, want recovered panic error", err)
	}
}
