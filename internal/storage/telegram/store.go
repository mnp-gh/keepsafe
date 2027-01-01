package telegram

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/telegram/query"
	"github.com/gotd/td/telegram/query/dialogs"
	"github.com/gotd/td/telegram/query/messages"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"obsignet/internal/storage"
)

const (
	// readAlign and readWindow are upload.getFile's rules for precise reads:
	// offset and limit in whole KiB, and no request crossing a 1 MiB boundary.
	readAlign  = 1 << 10
	readWindow = 1 << 20

	// deleteBatch is the most messages one channels.deleteMessages accepts.
	deleteBatch = 100
)

// Store implements storage.Backend: a Store is a private channel titled
// with its name.
func (backend *Backend) Store(ctx context.Context, title string) (storage.Store, error) {
	api := backend.client.API()
	found, err := findChannel(ctx, api, title)
	if err != nil {
		return nil, err
	}
	if found == nil {
		if _, err := api.ChannelsCreateChannel(ctx, &tg.ChannelsCreateChannelRequest{Broadcast: true, Title: title}); err != nil {
			return nil, err
		}
		if found, err = findChannel(ctx, api, title); err != nil {
			return nil, err
		}
		if found == nil {
			return nil, errors.New("telegram: created channel " + title + " but cannot find it")
		}
	}
	return backend.channel(found), nil
}

func (backend *Backend) channel(found *tg.Channel) *channel {
	return &channel{
		api:       backend.client.API(),
		uploader:  backend.client.Uploader(),
		input:     found.AsInput(),
		documents: map[int]*tg.Document{},
	}
}

// findChannel returns the channel with this title that the Storage Account
// created, or nil if there is none.
func findChannel(ctx context.Context, api *tg.Client, title string) (*tg.Channel, error) {
	var found *tg.Channel
	err := eachChannel(ctx, api, func(candidate *tg.Channel) {
		if candidate.Creator && candidate.Title == title {
			found = candidate
		}
	})
	return found, err
}

// eachChannel calls fn with every channel in the Storage Account's dialogs.
func eachChannel(ctx context.Context, api *tg.Client, fn func(*tg.Channel)) error {
	return query.GetDialogs(api).ForEach(ctx, func(_ context.Context, dialog dialogs.Elem) error {
		peer, ok := dialog.Peer.(*tg.InputPeerChannel)
		if !ok {
			return nil
		}
		if candidate := dialog.Entities.Channels()[peer.ChannelID]; candidate != nil {
			fn(candidate)
		}
		return nil
	})
}

// usable says whether the Storage Account can hold a Store in a channel: it
// created it, or administers it with the rights to post and delete, as after
// Hand.
func usable(candidate *tg.Channel) bool {
	rights, _ := candidate.GetAdminRights()
	return candidate.Creator || rights.PostMessages && rights.DeleteMessages
}

func storeInfo(found *tg.Channel) storage.StoreInfo {
	return storage.StoreInfo{ID: strconv.FormatInt(found.ID, 10), Title: found.Title}
}

// Stores implements storage.Sharing.
func (backend *Backend) Stores(ctx context.Context) ([]storage.StoreInfo, error) {
	var list []storage.StoreInfo
	err := eachChannel(ctx, backend.client.API(), func(candidate *tg.Channel) {
		if usable(candidate) {
			list = append(list, storeInfo(candidate))
		}
	})
	return list, err
}

// Open implements storage.Sharing. A deleted channel drops out of the
// dialogs, so it is reported as gone.
func (backend *Backend) Open(ctx context.Context, id string) (storage.Store, error) {
	found, err := backend.channelByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return backend.channel(found), nil
}

func (backend *Backend) channelByID(ctx context.Context, id string) (*tg.Channel, error) {
	var found *tg.Channel
	err := eachChannel(ctx, backend.client.API(), func(candidate *tg.Channel) {
		if usable(candidate) && strconv.FormatInt(candidate.ID, 10) == id {
			found = candidate
		}
	})
	if err == nil && found == nil {
		err = storage.ErrStoreGone
	}
	return found, err
}

// Create implements storage.Sharing. It takes the new channel from the
// reply, since titles need not be unique.
func (backend *Backend) Create(ctx context.Context, title string) (storage.StoreInfo, storage.Store, error) {
	updates, err := backend.client.API().ChannelsCreateChannel(ctx, &tg.ChannelsCreateChannelRequest{Broadcast: true, Title: title})
	if err != nil {
		return storage.StoreInfo{}, nil, err
	}
	if withChats, ok := updates.(interface{ GetChats() []tg.ChatClass }); ok {
		for _, chat := range withChats.GetChats() {
			if created, ok := chat.(*tg.Channel); ok {
				return storeInfo(created), backend.channel(created), nil
			}
		}
	}
	return storage.StoreInfo{}, nil, errors.New("telegram: created channel " + title + " but the reply doesn't name it")
}

// Hand implements storage.Sharing: messages.editChatCreator makes the
// Telegram user @to the channel's owner, confirmed with the Storage
// Account's 2FA password. Telegram keeps the Storage Account on as an admin.
func (backend *Backend) Hand(ctx context.Context, id, to string, password []byte) error {
	api := backend.client.API()
	found, err := backend.channelByID(ctx, id)
	if err != nil {
		return err
	}
	resolved, err := api.ContactsResolveUsername(ctx, &tg.ContactsResolveUsernameRequest{Username: strings.TrimPrefix(to, "@")})
	if err != nil {
		return refused(err)
	}
	var user *tg.User
	if peer, ok := resolved.Peer.(*tg.PeerUser); ok {
		user = resolved.MapUsers().UserToMap()[peer.UserID]
	}
	if user == nil {
		return fmt.Errorf("%w: telegram: %s is not a user", storage.ErrRefused, to)
	}
	current, err := api.AccountGetPassword(ctx)
	if err != nil {
		return err
	}
	check, err := auth.PasswordHash(password, current.SRPID, current.SRPB, current.SecureRandom, current.CurrentAlgo)
	if err != nil {
		return fmt.Errorf("%w: telegram: %v", storage.ErrRefused, err) // no 2FA password set
	}
	_, err = api.MessagesEditChatCreator(ctx, &tg.MessagesEditChatCreatorRequest{Peer: found.AsInputPeer(), UserID: user.AsInput(), Password: check})
	return refused(err)
}

// Drop implements storage.Sharing: only the channel's creator may delete it.
func (backend *Backend) Drop(ctx context.Context, id string) error {
	found, err := backend.channelByID(ctx, id)
	if err != nil {
		return err
	}
	if !found.Creator {
		return fmt.Errorf("%w: telegram: the Storage Account no longer owns channel %s", storage.ErrRefused, id)
	}
	_, err = backend.client.API().ChannelsDeleteChannel(ctx, found.AsInput())
	return err
}

// refused marks Telegram's own answers, such as PASSWORD_HASH_INVALID or
// USER_PRIVACY_RESTRICTED, as refusals; a failed connection stays as it is.
func refused(err error) error {
	if _, ok := tgerr.As(err); ok {
		return fmt.Errorf("%w: telegram: %v", storage.ErrRefused, err)
	}
	return err
}

// channel is one private Telegram channel, holding a Store. Each object is a
// document message, and its ref is the message ID.
type channel struct {
	api      *tg.Client
	uploader *uploader.Uploader // sends parts over several connections in parallel
	input    *tg.InputChannel

	mu        sync.Mutex
	documents map[int]*tg.Document // by message ID, so reads skip looking the message up
}

func (channel *channel) peer() *tg.InputPeerChannel {
	return &tg.InputPeerChannel{ChannelID: channel.input.ChannelID, AccessHash: channel.input.AccessHash}
}

// Put implements storage.Store.
func (channel *channel) Put(ctx context.Context, name string, data io.Reader, size int64) (string, error) {
	messageID, err := channel.send(ctx, name, data, size)
	return strconv.Itoa(messageID), err
}

// Get implements storage.Store.
func (channel *channel) Get(ctx context.Context, ref string, offset, length int64) ([]byte, error) {
	messageID, err := strconv.Atoi(ref)
	if err != nil {
		return nil, storage.ErrNotFound
	}
	return channel.read(ctx, messageID, offset, length)
}

// Delete implements storage.Store.
func (channel *channel) Delete(ctx context.Context, refs ...string) error {
	messageIDs := make([]int, len(refs))
	for i, ref := range refs {
		var err error
		if messageIDs[i], err = strconv.Atoi(ref); err != nil {
			return fmt.Errorf("telegram: %q is not a ref of this backend", ref)
		}
	}
	return channel.deleteMessages(ctx, messageIDs...)
}

func (channel *channel) send(ctx context.Context, name string, data io.Reader, size int64) (int, error) {
	file, err := channel.uploader.Upload(ctx, uploader.NewUpload(name, data, size))
	if err != nil {
		return 0, err
	}
	updates, err := channel.api.MessagesSendMedia(ctx, &tg.MessagesSendMediaRequest{
		Peer:   channel.peer(),
		Silent: true,
		Media: &tg.InputMediaUploadedDocument{
			File:       file,
			ForceFile:  true,
			MimeType:   "application/octet-stream",
			Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: name}},
		},
		// The same RandomID on a retry lets Telegram drop the duplicate.
		RandomID: randomID(),
	})
	if err != nil {
		return 0, err
	}
	return sentMessageID(updates)
}

func randomID() int64 {
	var id [8]byte
	rand.Read(id[:])
	return int64(binary.LittleEndian.Uint64(id[:]))
}

// sentMessageID finds the new message's ID in Telegram's reply to a send.
func sentMessageID(updates tg.UpdatesClass) (int, error) {
	if updates, ok := updates.(*tg.Updates); ok {
		for _, update := range updates.Updates {
			switch update := update.(type) {
			case *tg.UpdateMessageID:
				return update.ID, nil
			case *tg.UpdateNewChannelMessage:
				return update.Message.GetID(), nil
			}
		}
	}
	return 0, errors.New("telegram: no message ID in the reply to a send")
}

// readsAtOnce is how many windows of one read are fetched at once (#472):
// each is a round trip to Telegram, and one after another they add up.
const readsAtOnce = 4

// read fetches only the KiB-aligned windows that cover the range, a few
// at once, and puts them together in order.
//
// shortcut: reads go to the home DC only, which is where this account's
// uploads live; handle FILE_MIGRATE if a Chunk ever lives elsewhere.
func (channel *channel) read(ctx context.Context, messageID int, offset, length int64) ([]byte, error) {
	document, err := channel.document(ctx, messageID)
	if err != nil {
		return nil, err
	}
	var windows [][2]int64
	last := (offset + length + readAlign - 1) / readAlign * readAlign
	for start := offset / readAlign * readAlign; start < last; {
		end := min((start/readWindow+1)*readWindow, last)
		windows = append(windows, [2]int64{start, end})
		start = end
	}
	fetcher := &windowFetcher{channel: channel, messageID: messageID, document: document}
	parts, err := fetcher.all(ctx, windows)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, length)
	for i, window := range windows {
		part, skip := parts[i], max(offset-window[0], 0)
		if int64(len(part)) <= skip {
			return nil, io.ErrUnexpectedEOF
		}
		out = append(out, part[skip:min(int64(len(part)), skip+length-int64(len(out)))]...)
		if int64(len(part)) < window[1]-window[0] && int64(len(out)) < length {
			return nil, io.ErrUnexpectedEOF // the file ends before the range does
		}
	}
	return out, nil
}

// windowFetcher fetches the windows of one read, sharing its document: a
// stale file reference is looked up again once for the whole read.
type windowFetcher struct {
	channel   *channel
	messageID int

	mu        sync.Mutex
	document  *tg.Document
	refreshed bool
}

// all fetches every window, readsAtOnce at a time; the first error stops
// the rest.
func (fetcher *windowFetcher) all(ctx context.Context, windows [][2]int64) ([][]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	parts := make([][]byte, len(windows))
	errs := make([]error, len(windows))
	slots := make(chan struct{}, readsAtOnce)
	var wait sync.WaitGroup
	for i, window := range windows {
		slots <- struct{}{}
		wait.Go(func() {
			defer func() { <-slots }()
			if parts[i], errs[i] = fetcher.one(ctx, window[0], window[1]); errs[i] != nil {
				cancel()
			}
		})
	}
	wait.Wait()
	for _, err := range errs {
		if err != nil && !errors.Is(err, context.Canceled) {
			return nil, err
		}
	}
	return parts, errors.Join(errs...)
}

// one fetches the window [start, end).
func (fetcher *windowFetcher) one(ctx context.Context, start, end int64) ([]byte, error) {
	for {
		fetcher.mu.Lock()
		used := fetcher.document
		fetcher.mu.Unlock()
		file, err := fetcher.channel.api.UploadGetFile(ctx, &tg.UploadGetFileRequest{
			Precise:  true,
			Location: used.AsInputDocumentFileLocation(""),
			Offset:   start,
			Limit:    int(end - start),
		})
		if downloader.IsFileReferenceError(err) {
			if err := fetcher.refresh(ctx, used, err); err != nil {
				return nil, err
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		part, ok := file.(*tg.UploadFile)
		if !ok {
			return nil, io.ErrUnexpectedEOF
		}
		return part.Bytes, nil
	}
}

// refresh looks the message up again, as file references expire: once per
// read, and not at all if another window already has since used failed.
func (fetcher *windowFetcher) refresh(ctx context.Context, used *tg.Document, failed error) error {
	fetcher.mu.Lock()
	defer fetcher.mu.Unlock()
	if fetcher.document != used {
		return nil
	}
	if fetcher.refreshed {
		return failed
	}
	fetcher.refreshed = true
	fetcher.channel.forget(fetcher.messageID)
	document, err := fetcher.channel.document(ctx, fetcher.messageID)
	if err != nil {
		return err
	}
	fetcher.document = document
	return nil
}

// document returns the file a message holds, or storage.ErrNotFound.
func (channel *channel) document(ctx context.Context, messageID int) (*tg.Document, error) {
	channel.mu.Lock()
	document := channel.documents[messageID]
	channel.mu.Unlock()
	if document != nil {
		return document, nil
	}

	reply, err := channel.api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{
		Channel: channel.input,
		ID:      []tg.InputMessageClass{&tg.InputMessageID{ID: messageID}},
	})
	if err != nil {
		return nil, err
	}
	if found, ok := reply.(*tg.MessagesChannelMessages); ok && len(found.Messages) == 1 {
		if message, ok := found.Messages[0].(*tg.Message); ok {
			document = documentOf(message)
		}
	}
	if document == nil {
		return nil, storage.ErrNotFound
	}
	channel.remember(messageID, document)
	return document, nil
}

func documentOf(message *tg.Message) *tg.Document {
	media, ok := message.Media.(*tg.MessageMediaDocument)
	if !ok {
		return nil
	}
	document, _ := media.Document.(*tg.Document)
	return document
}

func (channel *channel) remember(messageID int, document *tg.Document) {
	channel.mu.Lock()
	defer channel.mu.Unlock()
	channel.documents[messageID] = document
}

func (channel *channel) forget(messageIDs ...int) {
	channel.mu.Lock()
	defer channel.mu.Unlock()
	for _, id := range messageIDs {
		delete(channel.documents, id)
	}
}

func (channel *channel) deleteMessages(ctx context.Context, messageIDs ...int) error {
	for batch := range slices.Chunk(messageIDs, deleteBatch) {
		if _, err := channel.api.ChannelsDeleteMessages(ctx, &tg.ChannelsDeleteMessagesRequest{Channel: channel.input, ID: batch}); err != nil {
			return err
		}
		channel.forget(batch...)
	}
	return nil
}

// List implements storage.Store. It skips service messages, such as the
// notice Telegram posts when a channel is created.
func (channel *channel) List(ctx context.Context) ([]storage.Object, error) {
	var list []storage.Object
	err := query.Messages(channel.api).GetHistory(channel.peer()).ForEach(ctx, func(_ context.Context, elem messages.Elem) error {
		message, ok := elem.Msg.(*tg.Message)
		if !ok {
			return nil
		}
		if document := documentOf(message); document != nil {
			channel.remember(message.ID, document)
			list = append(list, storage.Object{
				Ref:     strconv.Itoa(message.ID),
				Name:    fileName(document),
				Size:    document.Size,
				Created: time.Unix(int64(message.Date), 0),
			})
		}
		return nil
	})
	return list, err
}

// fileName is the name a document was sent with.
func fileName(document *tg.Document) string {
	for _, attribute := range document.Attributes {
		if name, ok := attribute.(*tg.DocumentAttributeFilename); ok {
			return name.FileName
		}
	}
	return ""
}
