package api

import (
	"net/http"
	"sort"

	"github.com/imfact-labs/mitum2/network/quicmemberlist"
	"github.com/pkg/errors"
)

type memberlistMember struct {
	Name      string `json:"name"`
	Address   string `json:"address"`
	Publickey string `json:"publickey"`
	ConnInfo  string `json:"conn_info"`
	IsSelf    bool   `json:"is_self"`
}

func HandleMemberlist(hd *Handlers, w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()

	b, err := handleMemberlist(hd)
	if err != nil {
		hd.Log().Err(err).Msg("get memberlist")
		HTTP2HandleError(w, err)

		return
	}

	HTTP2WriteHalBytes(hd.enc, w, b, http.StatusOK)
}

func handleMemberlist(hd *Handlers) ([]byte, error) {
	_, memberList, _, err := hd.client()
	if err != nil {
		return nil, err
	}

	if memberList == nil {
		return nil, errors.Errorf("memberlist is nil")
	}

	selfConn := hd.node.String()

	members := make([]memberlistMember, 0, memberList.MembersLen())

	memberList.Members(func(node quicmemberlist.Member) bool {
		var addr, pub string
		if node.Address() != nil {
			addr = node.Address().String()
		}

		if node.Publickey() != nil {
			pub = node.Publickey().String()
		}

		connInfo := node.ConnInfo().String()

		members = append(members, memberlistMember{
			Name:      node.Name(),
			Address:   addr,
			Publickey: pub,
			ConnInfo:  connInfo,
			IsSelf:    selfConn != "" && connInfo == selfConn,
		})

		return true
	})

	sort.Slice(members, func(i, j int) bool {
		if members[i].Name != members[j].Name {
			return members[i].Name < members[j].Name
		}

		return members[i].ConnInfo < members[j].ConnInfo
	})

	var hal Hal = NewBaseHal(members, NewHalLink(HandlerPathMemberlist, nil))
	hal = hal.AddExtras("count", len(members))
	hal = hal.AddExtras("self_conn_info", selfConn)

	return hd.enc.Marshal(hal)
}
