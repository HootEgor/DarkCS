package core

import (
	"DarkCS/bot/chat"
	"DarkCS/entity"
	"DarkCS/internal/lib/keymutex"
	"DarkCS/internal/lib/ratelimit"
	"DarkCS/internal/lib/safego"
	"DarkCS/internal/lib/sl"
	"DarkCS/internal/ws"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"
)

type Repository interface {
	CheckApiKey(key string) (string, string, error)
	SetApiKeyScope(username, scope string) error
	SaveMessage(message entity.Message) error
	GenerateApiKey(username, scope string) (string, error)

	SaveChatMessage(msg entity.ChatMessage) error
	GetChatMessages(platform, userID, channel string, limit, offset int) ([]entity.ChatMessage, error)
	ListMessagesSince(ctx context.Context, since time.Time, afterID primitive.ObjectID, platforms []string, limit int) ([]entity.ChatMessage, error)
	GetActiveChats() ([]entity.ChatSummary, error)
	CountUnreadPerChat(receipts map[string]time.Time) (map[string]int, error)
	CountIncomingSince(since map[string]time.Time) (map[string]int, error)
	ChatSummariesReady() bool
	ChatListVersion() int64
	RebuildChatSummaries() error
	EnsureIndexes() error
	Ping(ctx context.Context) error

	UploadFile(filename string, reader io.Reader, meta entity.FileMetadata) (primitive.ObjectID, int64, error)
	DownloadFile(fileID primitive.ObjectID) (string, entity.FileMetadata, io.ReadCloser, error)

	UpsertReadReceipt(username, platform, userID, channel string, readAt time.Time) error
	GetReadReceipts(username string) ([]entity.ChatReadReceipt, error)

	UpsertBusinessConnection(conn entity.BusinessConnection) error
	GetBusinessConnectionByID(connectionID string) (*entity.BusinessConnection, error)
	GetBusinessConnectionByOwner(ownerUserID int64) (*entity.BusinessConnection, error)
	ListBusinessConnections() ([]entity.BusinessConnection, error)
	UpsertBusinessContact(contact entity.BusinessContact) error
	GetBusinessContact(userID string) (*entity.BusinessContact, error)
	GetBusinessContacts(userIDs []string) ([]entity.BusinessContact, error)
	GetUsersByTelegramIDs(ids []int64) ([]entity.User, error)
	GetUsersByInstagramIDs(ids []string) ([]entity.User, error)
	GetUsersByPhones(phones []string) ([]entity.User, error)

	RegisterTelegramGroup(g entity.TelegramGroup) (*entity.TelegramGroup, error)
	MarkTelegramGroupLeft(chatID int64, at time.Time) error
	SetTelegramGroupStatus(chatID int64, status, reviewer string, at time.Time) error
	SetTelegramGroupTitle(chatID int64, title string) error
	GetTelegramGroup(chatID int64) (*entity.TelegramGroup, error)
	ListTelegramGroups(status string) ([]entity.TelegramGroup, error)
	UpsertGroupTopic(chatID, threadID int64, name string, closed *bool) error
	NameGroupTopicIfUnknown(chatID, threadID int64, name string) error
	ListGroupTopics(chatID int64) ([]entity.TelegramGroupTopic, error)
	MigrateTelegramGroup(oldChatID, newChatID int64) error
	UpsertGroupMember(u entity.TelegramGroupMemberUpdate) error
	SyncGroupAdmins(chatID int64, admins []entity.TelegramGroupMemberUpdate, memberCount int64, at time.Time) error
	SetTelegramGroupBotAdmin(chatID int64, isAdmin bool) error
	ListGroupMembers(chatID int64, includeLeft bool) ([]entity.TelegramGroupMember, error)
	GetGroupMember(chatID, userID int64) (*entity.TelegramGroupMember, error)
	SetGroupMemberPhoto(chatID, userID int64, fileID primitive.ObjectID, uniqueID string, checkedAt time.Time) error
	DeleteFile(fileID primitive.ObjectID) error

	EditChatMessageText(platform, userID, channel string, tgMessageID int64, text string, editedAt time.Time) (*entity.ChatMessage, error)
	MarkChatMessagesDeleted(platform, userID, channel string, tgMessageIDs []int64, deletedAt time.Time) ([]entity.ChatMessage, error)
	GetChatMessage(id primitive.ObjectID) (*entity.ChatMessage, error)
	GetChatMessageByTgID(platform, userID, channel string, tgMessageID int64) (*entity.ChatMessage, error)
	EditCrmChatMessage(id primitive.ObjectID, text string, mentions []entity.Mention, operatorID string, editedAt time.Time) (*entity.ChatMessage, error)
	MarkChatMessageDeleted(id primitive.ObjectID, operatorID string, deletedAt time.Time) (*entity.ChatMessage, error)
	SetChatMessageReactions(id primitive.ObjectID, reactions []entity.Reaction) (*entity.ChatMessage, error)
	SetParticipantReactions(u entity.ParticipantReactionUpdate) (*entity.ChatMessage, error)
	SetReactionCounts(platform, userID string, tgMessageID int64, counts []entity.ReactionCount) (*entity.ChatMessage, error)
	LatestIncomingTgMessageID(platform, userID, channel string, before time.Time) (int64, error)

	InsertScheduledMessage(msg entity.ScheduledMessage) error
	GetScheduledMessage(id primitive.ObjectID) (*entity.ScheduledMessage, error)
	ListPendingScheduledMessages(platform, userID, channel string) ([]entity.ScheduledMessage, error)
	UpdatePendingScheduledMessage(id primitive.ObjectID, text string, mentions []entity.Mention, sendAt time.Time) (*entity.ScheduledMessage, error)
	CancelPendingScheduledMessage(id primitive.ObjectID) (*entity.ScheduledMessage, error)
	ClaimDueScheduledMessage(now time.Time) (*entity.ScheduledMessage, error)
	FinishScheduledMessage(id primitive.ObjectID, status, errText, sentMessageID string) (*entity.ScheduledMessage, error)
	ResetStaleScheduledMessages(olderThan time.Time) (int64, error)

	GetEarliestLiveMessageTime(platform, userID, channel string) (*time.Time, error)
	InsertImportedMessages(msgs []entity.ChatMessage) (int, error)
	SaveHistoryImport(rec entity.ChatHistoryImport) error
	GetHistoryImport(platform, userID, channel string) (*entity.ChatHistoryImport, error)

	SaveChatState(ctx context.Context, state *chat.ChatState) error

	UpsertAssistant(assistant *entity.Assistant) (*entity.Assistant, error)
	GetAssistant(name string) (*entity.Assistant, error)
	GetAllAssistants() ([]entity.Assistant, error)

	GetAllQrStat() ([]entity.QrStat, error)

	FollowQr(smartSenderId string) error
	RegisterQr(smartSenderId string) error

	UpsertSchool(ctx context.Context, school *entity.School) error
	GetAllSchools(ctx context.Context) ([]entity.School, error)
	GetAllActiveSchools(ctx context.Context) ([]entity.School, error)
	GetInactiveSchools(ctx context.Context) ([]entity.School, error)
	SetSchoolActive(ctx context.Context, name string, active bool) error
	GetSchoolByCode(ctx context.Context, code string) (*entity.School, error)
}

type ProductService interface {
	ProductSearch(article string) (interface{}, error)
	GetProductInfo(articles []string) ([]entity.ProductInfo, error)
}

type MessageService interface {
	SendEventMessage(msg *entity.EventMessage) error
}

type Assistant interface {
	ComposeResponse(user *entity.User, systemMsg, userMsg string) (entity.AiAnswer, error)
	HandleCommand(user *entity.User, name string, args json.RawMessage) (interface{}, error)

	GetAudioText(fileURL string) (string, error)

	AttachNewFile() error
}

type AuthService interface {
	RegisterUser(name, email, phone string, telegramId int64) (*entity.User, error)
	GetUser(email, phone string, telegramId int64) (*entity.User, error)
	GetOrCreateUser(email, phone string, telegramId int64) (*entity.User, error)
	GetUserByUUID(uuid string) (*entity.User, error)
	GetUserByInstagramId(instagramId string) (*entity.User, error)
	GetUserBySmartSenderId(smartSenderId string) (*entity.User, error)
	UserExists(email, phone string, telegramId int64) (*entity.User, error)
	BlockUser(email, phone string, telegramId int64, block bool, role string) error
	UpdateUserFields(user *entity.User, fields map[string]any) error

	ActivatePromoCode(phone, code string) error

	GetActivePromoCodes() ([]entity.PromoCode, error)
	GeneratePromoCodes(number int) error
	GenerateRandomNumCode(length int) string
	SetSmartSenderId(email, phone string, telegramId int64, smartSenderId string) error

	UpdateConversation(user entity.User, conversation entity.DialogMessage) error
	ClearConversation(user *entity.User) error

	IsUserManager(email, phone string, telegramId int64) bool
}

type SmartService interface {
	EditLatestInputMessage(userId, text string) error
	SendMessage(userId, text string) error
}

type ZohoService interface {
	// CreateOrder creates a new order in the Zoho CRM system
	CreateOrder(order *entity.Order) error

	// GetOrders retrieves a list of orders for a specific user
	GetOrders(userInfo entity.UserInfo) ([]entity.OrderStatus, error)

	// GetOrdersDetailed retrieves detailed order information for a user
	GetOrdersDetailed(userInfo entity.UserInfo) ([]entity.OrderDetail, error)

	// GetOrdersDetailedByZohoId retrieves detailed order information using a stored Zoho contact ID
	GetOrdersDetailedByZohoId(zohoId string) ([]entity.OrderDetail, error)

	GetOrderProducts(orderId string) (string, error)

	CreateContact(user *entity.User) (string, error)

	// CreateRating creates a service rating in Zoho CRM
	CreateRating(rating entity.ServiceRating) error
}

// ZohoFunctionsService buffers and sends chat messages to Zoho Functions.
type ZohoFunctionsService interface {
	BufferMessage(contactID string, item entity.ZohoMessageItem)
}

type Core struct {
	chatList      chatListCache
	repo          Repository
	ms            MessageService
	ps            ProductService
	ass           Assistant
	authService   AuthService
	smartService  SmartService
	zoho          ZohoService
	zohoFn        ZohoFunctionsService
	authKey       string
	signingSecret string
	publicURL     string
	keys          *keyCache
	wsTickets     *wsTickets
	aiLocks       *keymutex.KeyMutex // serializes AI turns per user UUID
	aiSlots       chan struct{}      // bounds concurrent OpenAI turns
	aiLimiter     *ratelimit.Limiter // per-user AI request rate (nil/0 = unlimited)
	log           *slog.Logger
	wsHub         *ws.Hub
	messengers    map[string]chat.Messenger
	// businessMessenger builds a messenger that writes as a Telegram Business account
	// (by connection id); nil when the user bot is disabled.
	businessMessenger func(connectionID string) chat.Messenger
	// groupMessenger builds a messenger that posts into a group forum topic (0 = no topic);
	// groupLeaver makes the bot leave rejected groups. Both nil when the user bot is disabled.
	groupMessenger func(threadID int64) chat.Messenger
	groupLeaver    GroupLeaver
	// groupInspector asks Telegram about group members (admins, count, photos); nil when
	// the user bot is disabled, then the member list is served from the registry only.
	groupInspector GroupInspector
}

// defaultAIConcurrency is used until SetAILimits is called.
const defaultAIConcurrency = 16

// SetAILimits configures per-user AI rate limiting (perMinute <= 0 disables it) and the
// number of OpenAI turns allowed at once. Call before serving requests.
func (c *Core) SetAILimits(perMinute, concurrency int) {
	c.aiLimiter = ratelimit.New(perMinute, time.Minute)
	if concurrency > 0 {
		c.aiSlots = make(chan struct{}, concurrency)
	}
}

func New(log *slog.Logger) *Core {
	return &Core{
		log:        log.With(sl.Module("core")),
		keys:       newKeyCache(),
		wsTickets:  &wsTickets{m: make(map[string]wsTicket)},
		aiLocks:    keymutex.New(),
		aiSlots:    make(chan struct{}, defaultAIConcurrency),
		messengers: make(map[string]chat.Messenger),
	}
}

func (c *Core) SetRepository(repo Repository) {
	c.repo = repo
}

func (c *Core) SetAuthKey(key string) {
	c.authKey = key
}

func (c *Core) SetMessageService(ms MessageService) {
	c.ms = ms
}

func (c *Core) SetProductService(ps ProductService) {
	c.ps = ps
}

func (c *Core) SetAuthService(auth AuthService) {
	c.authService = auth
}

func (c *Core) SetAssistant(ass Assistant) {
	c.ass = ass
}

func (c *Core) SetSmartService(smart SmartService) {
	c.smartService = smart
}

func (c *Core) SetZohoService(zoho ZohoService) {
	c.zoho = zoho
}

func (c *Core) SetZohoFunctionsService(zf ZohoFunctionsService) {
	c.zohoFn = zf
}

func (c *Core) SetWsHub(hub *ws.Hub) {
	c.wsHub = hub
}

// SetSigningSecret sets the HMAC secret used to sign file download URLs.
func (c *Core) SetSigningSecret(secret string) {
	c.signingSecret = secret
}

// SetPublicURL sets the public base URL used for file download links sent to external platforms.
func (c *Core) SetPublicURL(url string) {
	c.publicURL = url
}

// FileSigningSecret returns the HMAC secret used to sign file download URLs.
func (c *Core) FileSigningSecret() string {
	return c.signingSecret
}

func (c *Core) SetPlatformMessenger(platform string, m chat.Messenger) {
	c.messengers[platform] = m
}

// SetBusinessMessengerFactory enables CRM replies in Telegram Business chats.
func (c *Core) SetBusinessMessengerFactory(f func(connectionID string) chat.Messenger) {
	c.businessMessenger = f
}

// SetGroupMessengerFactory enables CRM replies in Telegram group chats (per forum topic).
func (c *Core) SetGroupMessengerFactory(f func(threadID int64) chat.Messenger) {
	c.groupMessenger = f
}

// SetGroupLeaver lets rejecting a group in the CRM make the bot leave it.
func (c *Core) SetGroupLeaver(l GroupLeaver) {
	c.groupLeaver = l
}

// SetGroupInspector lets the CRM member list query Telegram for admins, member count and photos.
func (c *Core) SetGroupInspector(i GroupInspector) {
	c.groupInspector = i
}

func (c *Core) Init() {
	go func() {
		for {
			now := time.Now()
			nextRun := time.Date(now.Year(), now.Month(), now.Day(), 21, 00, 0, 0, now.Location())

			if now.After(nextRun) {
				nextRun = nextRun.Add(24 * time.Hour)
			}
			c.log.With(
				slog.Time("nextRun", nextRun),
			).Info("next assistants product list update")

			time.Sleep(time.Until(nextRun))

			safego.Run(c.log, "product list update", func() { _ = c.AttachNewFile() })
		}
	}()

	// Everything below needs the database; with mongo disabled c.repo is nil.
	if c.repo == nil {
		return
	}

	if err := c.repo.EnsureIndexes(); err != nil {
		c.log.Error("failed to ensure indexes (duplicates? run cmd/dedupe-users)", sl.Err(err))
	}

	// The chat list reads stored per-chat summaries; until this finishes it falls back to
	// grouping the whole message history, so it runs in the background.
	safego.Go(c.log, "chat summary rebuild", func() {
		started := time.Now()
		if err := c.repo.RebuildChatSummaries(); err != nil {
			c.log.Error("chat summary rebuild failed; the chat list keeps the slow path", sl.Err(err))
			return
		}
		c.log.Info("chat summaries rebuilt", slog.Duration("took", time.Since(started)))
	})
}

// Health reports whether the database is reachable. With mongo disabled there is
// nothing to check.
func (c *Core) Health(ctx context.Context) error {
	if c.repo == nil {
		return nil
	}
	return c.repo.Ping(ctx)
}

func (c *Core) SendMail(message *entity.MailMessage) (interface{}, error) {
	return nil, nil
}
