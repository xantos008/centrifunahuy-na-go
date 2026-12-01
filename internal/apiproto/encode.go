// Modified by the Cedrazeka authors, 2026. See NOTICE.

package apiproto

// ResultEncoder ...
type ResultEncoder interface {
	EncodePublish(*PublishResult) ([]byte, error)
	EncodeBroadcast(*BroadcastResult) ([]byte, error)
	EncodeSubscribe(*SubscribeResult) ([]byte, error)
	EncodeUnsubscribe(*UnsubscribeResult) ([]byte, error)
	EncodeDisconnect(*DisconnectResult) ([]byte, error)
	EncodePresence(*PresenceResult) ([]byte, error)
	EncodePresenceStats(*PresenceStatsResult) ([]byte, error)
	EncodeHistory(*HistoryResult) ([]byte, error)
	EncodeHistoryRemove(*HistoryRemoveResult) ([]byte, error)
	EncodeInfo(*InfoResult) ([]byte, error)
	EncodeRPC(*RPCResult) ([]byte, error)
	EncodeRefresh(*RefreshResult) ([]byte, error)
	EncodeChannels(*ChannelsResult) ([]byte, error)
	EncodeConnections(*ConnectionsResult) ([]byte, error)
	EncodeUpdateUserStatus(*UpdateUserStatusResult) ([]byte, error)
	EncodeGetUserStatus(*GetUserStatusResult) ([]byte, error)
	EncodeDeleteUserStatus(*DeleteUserStatusResult) ([]byte, error)
	EncodeBlockUser(*BlockUserResult) ([]byte, error)
	EncodeUnblockUser(*UnblockUserResult) ([]byte, error)
	EncodeRevokeToken(*RevokeTokenResult) ([]byte, error)
	EncodeInvalidateUserTokens(*InvalidateUserTokensResult) ([]byte, error)
	EncodeMapPublish(*MapPublishResult) ([]byte, error)
	EncodeMapRemove(*MapRemoveResult) ([]byte, error)
	EncodeMapReadState(*MapReadStateResult) ([]byte, error)
	EncodeMapReadStream(*MapReadStreamResult) ([]byte, error)
	EncodeMapStats(*MapStatsResult) ([]byte, error)
	EncodeMapClear(*MapClearResult) ([]byte, error)
	EncodeSharedPollPublish(*SharedPollPublishResult) ([]byte, error)
}
