// Modified by the Cedrazeka authors, 2026. See NOTICE.

package apiproto

// RequestDecoder ...
type RequestDecoder interface {
	DecodeBatch([]byte) (*BatchRequest, error)
	DecodePublish([]byte) (*PublishRequest, error)
	DecodeBroadcast([]byte) (*BroadcastRequest, error)
	DecodeSubscribe([]byte) (*SubscribeRequest, error)
	DecodeUnsubscribe([]byte) (*UnsubscribeRequest, error)
	DecodeDisconnect([]byte) (*DisconnectRequest, error)
	DecodePresence([]byte) (*PresenceRequest, error)
	DecodePresenceStats([]byte) (*PresenceStatsRequest, error)
	DecodeHistory([]byte) (*HistoryRequest, error)
	DecodeHistoryRemove([]byte) (*HistoryRemoveRequest, error)
	DecodeInfo([]byte) (*InfoRequest, error)
	DecodeRPC([]byte) (*RPCRequest, error)
	DecodeRefresh([]byte) (*RefreshRequest, error)
	DecodeChannels([]byte) (*ChannelsRequest, error)
	DecodeConnections([]byte) (*ConnectionsRequest, error)
	DecodeUpdateUserStatus([]byte) (*UpdateUserStatusRequest, error)
	DecodeGetUserStatus([]byte) (*GetUserStatusRequest, error)
	DecodeDeleteUserStatus([]byte) (*DeleteUserStatusRequest, error)
	DecodeBlockUser([]byte) (*BlockUserRequest, error)
	DecodeUnblockUser([]byte) (*UnblockUserRequest, error)
	DecodeRevokeToken([]byte) (*RevokeTokenRequest, error)
	DecodeInvalidateUserTokens([]byte) (*InvalidateUserTokensRequest, error)
	DecodeMapPublish([]byte) (*MapPublishRequest, error)
	DecodeMapRemove([]byte) (*MapRemoveRequest, error)
	DecodeMapReadState([]byte) (*MapReadStateRequest, error)
	DecodeMapReadStream([]byte) (*MapReadStreamRequest, error)
	DecodeMapStats([]byte) (*MapStatsRequest, error)
	DecodeMapClear([]byte) (*MapClearRequest, error)
	DecodeSharedPollPublish([]byte) (*SharedPollPublishRequest, error)
}
