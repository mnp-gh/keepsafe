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
	"sync"
	"time"

	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/telegram/query"
	"github.com/gotd/td/telegram/query/dialogs"
	"github.com/gotd/td/telegram/query/messages"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"

	"keepsafe/internal/storage"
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
	return &channel{
		api:       api,
		uploader:  backend.client.Uploader(),
		input:     found.AsInput(),
		documents: map[int]*tg.Document{},
	}, nil
}

// findChannel returns the channel with this title that the Storage Account
// created, or nil if there is none.
func findChannel(ctx context.Context, api *tg.Client, title string) (*tg.Channel, error) {
	var found *tg.Channel
	err := query.GetDialogs(api).ForEach(ctx, func(_ context.Context, dialog dialogs.Elem) error {
		peer, ok := dialog.Peer.(*tg.InputPeerChannel)
		if !ok {
			return nil
		}
		if candidate := dialog.Entities.Channels()[peer.ChannelID]; candidate != nil && candidate.Creator && candidate.Title == title {
			found = candidate
		}
		return nil
	})
	return found, err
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

// read fetches only the KiB-aligned windows that cover the range.
//
// shortcut: reads go to the home DC only, which is where this account's
// uploads live; handle FILE_MIGRATE if a Chunk ever lives elsewhere.
func (channel *channel) read(ctx context.Context, messageID int, offset, length int64) ([]byte, error) {
	document, err := channel.document(ctx, messageID)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, length)
	for refreshed := false; int64(len(out)) < length; {
		position := offset + int64(len(out))
		start := position / readAlign * readAlign
		windowEnd := (start/readWindow + 1) * readWindow
		end := min(windowEnd, (offset+length+readAlign-1)/readAlign*readAlign)

		file, err := channel.api.UploadGetFile(ctx, &tg.UploadGetFileRequest{
			Precise:  true,
			Location: document.AsInputDocumentFileLocation(""),
			Offset:   start,
			Limit:    int(end - start),
		})
		if downloader.IsFileReferenceError(err) && !refreshed {
			// File references expire; look the message up again, once.
			refreshed = true
			channel.forget(messageID)
			if document, err = channel.document(ctx, messageID); err != nil {
				return nil, err
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		part, ok := file.(*tg.UploadFile)
		skip := position - start
		if !ok || int64(len(part.Bytes)) <= skip {
			return nil, io.ErrUnexpectedEOF
		}
		wanted := length - int64(len(out))
		out = append(out, part.Bytes[skip:min(int64(len(part.Bytes)), skip+wanted)]...)
	}
	return out, nil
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
