package gotiktoklive

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand"
	"strings"
	"time"

	"github.com/erni27/imcache"
	pb "github.com/mrpoundsign/gotiktoklive/proto"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

const (
	messageHistoryTimeout = 15 * time.Minute
)

var (
	msgIDCache imcache.Cache[int64, struct{}]
)

func getRandomDeviceID() string {
	const chars = "0123456789"
	b := make([]byte, 20)
	for i := range b {
		b[i] = chars[rand.Intn(len(chars))]
	}
	return string(b)
}

func parseMsg(msg *pb.WebcastResponse_Message, warnHandler func(...interface{}), debugHandler func(...interface{}), enableExperimentalEvents bool) (out Event, err error) {
	// Recover from panics while parsing a single message (for example, unexpected
	// nil fields in a server payload). Without this, a single malformed message
	// crashes the readSocket goroutine and brings down the whole process.
	defer func() {
		if r := recover(); r != nil {
			out = nil
			err = fmt.Errorf("recovered from panic while parsing message %q: %v", msg.GetMethod(), r)
		}
	}()
	tReflect, err := protoregistry.GlobalTypes.FindMessageByName(protoreflect.FullName(msg.Method))
	if err != nil {
		base := base64.RawStdEncoding.EncodeToString(msg.Payload)
		debugHandler(fmt.Sprintf("cannot find type %s:\n%s ", msg.Method, base))
		return nil, nil
	}
	m := tReflect.New().Interface()
	if err = proto.Unmarshal(msg.Payload, m); err != nil {
		base := base64.RawStdEncoding.EncodeToString(msg.Payload)
		err = fmt.Errorf("failed to unmarshal proto %T: %w\n%s", m, err, base)
		debugHandler(err)
		warnHandler(fmt.Errorf("failed to unmarshal proto %T: %w", m, err))
		return nil, nil
	}
	switch pt := m.(type) {
	case *pb.RoomMessage:
		cm := pt.GetCommon()
		return RoomEvent{
			MessageID: cm.GetMsgId(),
			Timestamp: cm.GetCreateTime(),
			Type:      cm.GetMethod(),
			Message:   pt.Content,
			isHistory: msg.IsHistory || cachedHistory(cm.GetMsgId()),
		}, nil
	case *pb.WebcastRoomPinMessage:
		{
			cm := pt.GetCommon()
			tReflect, err := protoregistry.GlobalTypes.FindMessageByName(protoreflect.FullName(pt.OriginalMsgType))
			if err != nil {
				base := base64.RawStdEncoding.EncodeToString(msg.Payload)
				debugHandler("cannot find proto type for pin message %s:\n%s ", msg.Method, base)
				return RoomEvent{
					MessageID: msg.MsgId,
					Timestamp: cm.GetCreateTime(),
					Type:      pt.OriginalMsgType,
					Message:   "<unknown>",
					isHistory: msg.IsHistory || cachedHistory(cm.GetMsgId()),
				}, nil
			}
			m := tReflect.New().Interface()
			if err = proto.Unmarshal(pt.PinnedMessage, m); err != nil {
				base := base64.RawStdEncoding.EncodeToString(msg.Payload)
				err = fmt.Errorf("failed to unmarshal proto %T: %w\n%s", m, err, base)
				debugHandler(err)
				warnHandler(fmt.Errorf("failed to unmarshal proto %T: %w", m, err))
				return RoomEvent{
					MessageID: msg.MsgId,
					Timestamp: cm.GetCreateTime(),
					Type:      pt.OriginalMsgType,
					Message:   "<unknown>",
					isHistory: msg.IsHistory || cachedHistory(cm.GetMsgId()),
				}, nil
			}

			typeStr := pt.OriginalMsgType
			msgPinned := "<unknown pinned type>"
			switch pt2 := m.(type) {
			// Todo make a pin return type
			case *pb.WebcastChatMessage:
				return ChatEvent{
					MessageID: cm.GetMsgId(),
					Timestamp: cm.GetCreateTime(),
					Comment:   "<pinned>: " + pt2.Content,
					User:      toUser(pt2.User),
					isHistory: msg.IsHistory || cachedHistory(cm.GetMsgId()),
				}, nil
			default:
				base := base64.RawStdEncoding.EncodeToString(pt.PinnedMessage)
				err = fmt.Errorf("unimplemented pinned message type %T\n%s", m, base)
				debugHandler(err)
				warnHandler(fmt.Sprintf("unimplemented pinned message type %T", m))

			}
			return RoomEvent{
				MessageID: cm.GetMsgId(),
				Timestamp: cm.GetCreateTime(),
				Type:      typeStr,
				Message:   msgPinned,
				isHistory: msg.IsHistory || cachedHistory(cm.GetMsgId()),
			}, nil
		}
	case *pb.WebcastChatMessage:
		cm := pt.GetCommon()
		return ChatEvent{
			MessageID:    cm.GetMsgId(),
			Comment:      pt.Content,
			User:         toUser(pt.User),
			UserIdentity: toUserIdentity(pt.UserIdentity),
			Timestamp:    cm.GetCreateTime(),
			isHistory:    msg.IsHistory || cachedHistory(cm.GetMsgId()),
		}, nil
	case *pb.WebcastMemberMessage:
		cm := pt.GetCommon()
		return UserEvent{
			MessageID: cm.GetMsgId(),
			Timestamp: cm.GetCreateTime(),
			Event:     toUserType(pt.Action.String()),
			User:      toUser(pt.User),
			isHistory: msg.IsHistory || cachedHistory(cm.GetMsgId()),
		}, nil
	case *pb.WebcastLiveGameIntroMessage:
		cm := pt.GetCommon()
		return RoomEvent{
			MessageID: cm.GetMsgId(),
			Timestamp: cm.GetCreateTime(),
			Type:      cm.GetMethod(),
			Message:   pt.GetGameText().GetDefaultPattern(),
			isHistory: msg.IsHistory || cachedHistory(cm.GetMsgId()),
		}, nil
	case *pb.WebcastRoomMessage:
		cm := pt.GetCommon()
		msgID := cm.GetMsgId()
		return RoomEvent{
			MessageID: msgID,
			Timestamp: cm.GetCreateTime(),
			Type:      cm.GetMethod(),
			// TODO: Make this actually use pieces list and fill out the format text correctly.
			Message:   cm.GetDisplayText().GetDefaultPattern(),
			isHistory: msg.IsHistory || (msgID != 0 && cachedHistory(msgID)),
		}, nil
	case *pb.WebcastRoomUserSeqMessage:
		cm := pt.GetCommon()
		return ViewersEvent{
			MessageID: cm.GetMsgId(),
			Timestamp: cm.GetCreateTime(),
			Viewers:   int(pt.Total),
			isHistory: msg.IsHistory || cachedHistory(cm.GetMsgId()),
		}, nil
	case *pb.WebcastSocialMessage:
		cm := pt.GetCommon()
		msgID := cm.GetMsgId()
		return UserEvent{
			MessageID: msgID,
			Timestamp: cm.GetCreateTime(),
			Event:     toUserType(cm.GetDisplayText().GetKey()),
			User:      toUser(pt.User),
			isHistory: msg.IsHistory || (msgID != 0 && cachedHistory(msgID)),
		}, nil
	case *pb.WebcastGiftMessage:
		if pt.GiftId == 0 && pt.User == nil {
			return nil, nil
		}
		cm := pt.GetCommon()
		gift := pt.GetGift()

		var iconURLs []string
		if src := gift.GetIcon().GetUrlList(); len(src) > 0 {
			iconURLs = make([]string, len(src))
			copy(iconURLs, src)
		}
		var imageURLs []string
		if src := gift.GetImage().GetUrlList(); len(src) > 0 {
			imageURLs = make([]string, len(src))
			copy(imageURLs, src)
		} else if src := gift.GetPreviewImage().GetUrlList(); len(src) > 0 {
			imageURLs = make([]string, len(src))
			copy(imageURLs, src)
		}

		return GiftEvent{
			MessageID:    cm.GetMsgId(),
			Timestamp:    cm.GetCreateTime(),
			ID:           pt.GiftId,
			GroupID:      pt.GroupId,
			Name:         gift.GetName(),
			Describe:     gift.GetDescribe(),
			Diamonds:     int(gift.GetDiamondCount()),
			RepeatCount:  int(pt.RepeatCount),
			RepeatEnd:    pt.RepeatEnd == 1,
			Type:         int(gift.GetType()),
			ToUserID:     int64(pt.GetUserGiftReciever().GetUserId()),
			User:         toUser(pt.User),
			UserIdentity: toUserIdentity(pt.UserIdentity),
			IconURLs:     iconURLs,
			ImageURLs:    imageURLs,
			isHistory:    msg.IsHistory || cachedHistory(cm.GetMsgId()),
			IsComboGift:  pt.GroupId != 0,
		}, nil
	case *pb.WebcastLikeMessage:
		cm := pt.GetCommon()
		return LikeEvent{
			MessageID:   cm.GetMsgId(),
			Timestamp:   cm.GetCreateTime(),
			Likes:       int(pt.Count),
			TotalLikes:  int(pt.Total),
			User:        toUser(pt.User),
			DisplayType: cm.GetMethod(),
			Label:       cm.GetDisplayText().String(),
			isHistory:   msg.IsHistory || cachedHistory(cm.GetMsgId()),
		}, nil

	case *pb.WebcastQuestionNewMessage:
		cm := pt.GetCommon()
		details := pt.GetDetails()
		return QuestionEvent{
			MessageID: cm.GetMsgId(),
			Timestamp: cm.GetCreateTime(),
			Quesion:   details.GetText(),
			User:      toUser(details.GetUser()),
			isHistory: msg.IsHistory || cachedHistory(cm.GetMsgId()),
		}, nil

	case *pb.WebcastControlMessage:
		cm := pt.GetCommon()
		return ControlEvent{
			MessageID:   cm.GetMsgId(),
			Timestamp:   cm.GetCreateTime(),
			Action:      int(pt.Action),
			Description: pt.Action.String(),
			isHistory:   msg.IsHistory || cachedHistory(cm.GetMsgId()),
		}, nil

	case *pb.WebcastLinkMicBattle:
		cm := pt.GetCommon()
		users := []*User{}
		for _, u := range pt.HostTeam {
			if u == nil {
				continue
			}
			groups := u.HostGroup
			for _, group := range groups {
				if group == nil {
					continue
				}
				for _, user := range group.Host {
					if user == nil {
						continue
					}
					urls := make([]string, 5)
					for _, img := range user.Images {
						if img == nil {
							continue
						}
						urls = append(urls, img.UrlList...)
					}
					users = append(users, &User{
						ID:       int64(user.Id),
						Username: user.ProfileId,
						Nickname: user.Name,
						ProfilePicture: &ProfilePicture{
							Urls: urls,
						},
					})

				}

			}
		}
		return MicBattleEvent{
			MessageID: cm.GetMsgId(),
			Timestamp: cm.GetCreateTime(),
			Users:     users,
			isHistory: msg.IsHistory || cachedHistory(cm.GetMsgId()),
		}, nil

	case *pb.WebcastLinkMicArmies:
		cm := pt.GetCommon()
		battles := []*Battle{}
		for _, b := range pt.BattleItems {
			if b == nil {
				continue
			}
			battle := &Battle{
				Host:   int64(b.HostUserId),
				Groups: []*BattleGroup{},
			}
			for _, g := range b.BattleGroups {
				if g == nil {
					continue
				}
				group := BattleGroup{
					Points: int(g.Points),
					Users:  []*User{},
				}
				for _, u := range g.Users {
					group.Users = append(group.Users, toUser(u))
				}
				battle.Groups = append(battle.Groups, &group)
			}
			battles = append(battles, battle)
		}
		return BattlesEvent{
			MessageID: cm.GetMsgId(),
			Timestamp: cm.GetCreateTime(),
			Status:    int(pt.BattleStatus),
			Battles:   battles,
			isHistory: msg.IsHistory || cachedHistory(cm.GetMsgId()),
		}, nil
	case *pb.WebcastLiveIntroMessage:
		cm := pt.GetCommon()
		return IntroEvent{
			MessageID: cm.GetMsgId(),
			Timestamp: cm.GetCreateTime(),
			ID:        int(pt.RoomId),
			Title:     pt.Content,
			User:      toUser(pt.Host),
			isHistory: msg.IsHistory || cachedHistory(cm.GetMsgId()),
		}, nil

	case *pb.WebcastInRoomBannerMessage:
		var data interface{}
		// TODO: should we make a type for this instead of unmarshalling to see it is an error then feeding it up?
		err = json.Unmarshal([]byte(pt.GetJson()), &data)
		if err != nil {
			return nil, fmt.Errorf("WebcastInRoomBannerMessage: %w\n%s", err, data)
		}

		hdr := pt.GetHeader()
		return RoomBannerEvent{
			MessageID: hdr.GetMsgId(),
			Timestamp: hdr.GetCreateTime(),
			Data:      data,
			isHistory: msg.IsHistory || cachedHistory(hdr.GetMsgId()),
		}, nil

	case *pb.WebcastEmoteChatMessage:
		msgID := pt.GetCommon().GetMsgId()
		var emotes []Emote
		for _, em := range pt.GetEmoteList() {
			if em == nil {
				continue
			}
			var urls []string
			if src := em.GetImage().GetUrlList(); len(src) > 0 {
				urls = make([]string, len(src))
				copy(urls, src)
			}
			if em.GetEmoteId() == "" && em.GetUuid() == "" && len(urls) == 0 {
				continue
			}
			emotes = append(emotes, Emote{
				ID:        em.GetEmoteId(),
				UUID:      em.GetUuid(),
				ImageURLs: urls,
			})
		}
		return EmoteChatEvent{
			MessageID:    msgID,
			Timestamp:    pt.GetCommon().GetCreateTime(),
			User:         toUser(pt.GetUser()),
			UserIdentity: toUserIdentity(pt.GetUserIdentity()),
			Emotes:       emotes,
			isHistory:    msg.IsHistory || (msgID != 0 && cachedHistory(msgID)),
		}, nil

	case *pb.WebcastSubNotifyMessage:
		msgID := pt.GetCommon().GetMsgId()
		return SubNotifyEvent{
			MessageID:          msgID,
			Timestamp:          pt.GetCommon().GetCreateTime(),
			User:               toUser(pt.GetUser()),
			SubMonth:           pt.GetSubMonth(),
			SubscribeType:      pt.GetSubscribeType().String(),
			OldSubscribeStatus: pt.GetOldSubscribeStatus().String(),
			SubscribingStatus:  pt.GetSubscribingStatus().String(),
			IsSend:             pt.GetIsSend(),
			IsCustom:           pt.GetIsCustom(),
			isHistory:          msg.IsHistory || (msgID != 0 && cachedHistory(msgID)),
		}, nil

	case *pb.WebcastBarrageMessage:
		msgID := pt.GetCommon().GetMsgId()
		var pbUser *pb.User
		var currentGrade int
		if fl := pt.GetFansLevelParam(); fl != nil {
			pbUser = fl.GetUser()
			currentGrade = int(fl.GetCurrentGrade())
		}
		if ug := pt.GetUserGradeParam(); ug != nil {
			if pbUser == nil {
				pbUser = ug.GetUser()
			}
			if currentGrade == 0 {
				currentGrade = int(ug.GetCurrentGrade())
			}
		}
		if pbUser == nil {
			for _, piece := range pt.GetContent().GetPiecesList() {
				if uv := piece.GetUserValue(); uv != nil && uv.GetUser() != nil {
					pbUser = uv.GetUser()
					break
				}
			}
		}
		var iconURLs []string
		if src := pt.GetIcon().GetUrlList(); len(src) > 0 {
			iconURLs = make([]string, len(src))
			copy(iconURLs, src)
		}
		return BarrageEvent{
			MessageID:    msgID,
			Timestamp:    pt.GetCommon().GetCreateTime(),
			MsgType:      int32(pt.GetMsgType()),
			Type:         pt.GetMsgType().String(),
			EventName:    pt.GetEvent().GetEventName(),
			User:         toUser(pbUser),
			IconURLs:     iconURLs,
			Content:      pt.GetContent().GetDefaultPattern(),
			CurrentGrade: currentGrade,
			GiftSubCount: pt.GetSubscribeGiftParam().GetGiftSubCount(),
			isHistory:    msg.IsHistory || (msgID != 0 && cachedHistory(msgID)),
		}, nil

	default:
		base := base64.RawStdEncoding.EncodeToString(msg.Payload)
		err = fmt.Errorf("unimplemented type %T\n%s", m, base)
		debugHandler(err)
		warnHandler(fmt.Sprintf("unimplemented type %T", m))
		return nil, nil
	}
}

func cachedHistory(id int64) bool {
	_, present := msgIDCache.GetOrSet(id, struct{}{}, imcache.WithExpiration(messageHistoryTimeout))
	return present
}

func defaultLogHandler(i ...interface{}) {
	slog.Debug(fmt.Sprint(i...), "logger", "gotiktoklive-default")
}

func routineErrHandler(err ...interface{}) {
	slog.Debug(fmt.Sprint(err...), "logger", "gotiktoklive-default")
}

func toUser(u *pb.User) *User {
	if u == nil {
		return &User{}
	}
	username := u.DisplayId
	if username == "" {
		username = u.Nickname
	}
	if username == "" {
		username = u.IdStr
	}
	user := User{
		ID:       int64(u.Id),
		Username: username,
		Nickname: u.Nickname,
	}

	if urls := firstNonEmptyImageURLs(u.GetAvatarLarge(), u.GetAvatarJpg(), u.GetAvatarMedium(), u.GetAvatarThumb()); len(urls) > 0 {
		user.ProfilePicture = &ProfilePicture{
			Urls: urls,
		}
	}

	user.ExtraAttributes = &ExtraAttributes{
		FollowRole: int(u.UserRole),
	}

	if u.BadgeList != nil {
		var badges []*UserBadge
		for _, badge := range u.BadgeList {
			if badge == nil {
				continue
			}
			badges = append(badges, &UserBadge{
				Type: badge.DisplayType.String(),
				Name: badge.String(),
			})
		}
		user.Badge = &BadgeAttributes{
			Badges: badges,
		}
	}
	return &user
}

func firstNonEmptyImageURLs(imgs ...*pb.Image) []string {
	for _, img := range imgs {
		if img == nil {
			continue
		}
		var out []string
		for _, u := range img.GetUrlList() {
			if trimmed := strings.TrimSpace(u); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

func toUserIdentity(uid *pb.UserIdentity) *UserIdentity {
	if uid == nil {
		return nil
	}
	return &UserIdentity{
		IsGiftGiver:       uid.IsGiftGiverOfAnchor,
		IsSubscriber:      uid.IsSubscriberOfAnchor,
		IsMutualFollowing: uid.IsMutualFollowingWithAnchor,
		IsFollower:        uid.IsFollowerOfAnchor,
		IsModerator:       uid.IsModeratorOfAnchor,
		IsAnchor:          uid.IsAnchor,
	}
}

func copyMap(m map[string]string) map[string]string {
	out := make(map[string]string)
	for key, value := range m {
		out[key] = value
	}
	return out
}

func toUserType(displayType string) userEventType {
	switch displayType {
	case "pm_main_follow_message_viewer_2":
		return USER_FOLLOW
	case "pm_mt_guidance_share":
		return USER_SHARE
	case "live_room_enter_toast":
		return USER_JOIN
	case "JOINED":
		return USER_JOIN
	}
	return userEventType(fmt.Sprintf("User type not implemented, please report: %s", displayType))
}
