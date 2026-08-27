package telegram

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

type Client struct {
	api    *tgbotapi.BotAPI
	chatID int64

	sem chan struct{}
}

func New(token string, chatID int64) (*Client, error) {
	api, err := tgbotapi.NewBotAPI(token)
	if err != nil {
		return nil, fmt.Errorf("telegram: %w", err)
	}
	return &Client{
		api:    api,
		chatID: chatID,
		sem:    make(chan struct{}, 8),
	}, nil
}

func (c *Client) acquire() func() {
	c.sem <- struct{}{}
	return func() { <-c.sem }
}

type UploadResult struct {
	MessageID int
	FileID    string
}

func (c *Client) Upload(ctx context.Context, name string, content []byte, dir string) (*UploadResult, error) {
	release := c.acquire()
	defer release()

	file := tgbotapi.FileBytes{Name: name, Bytes: content}
	msg := tgbotapi.NewDocument(c.chatID, file)
	if dir != "" {
		msg.Caption = "#dir_" + dir
	}

	sent, err := c.api.Send(msg)
	if err != nil {
		return nil, fmt.Errorf("telegram upload %q: %w", name, err)
	}
	if sent.Document == nil {
		return nil, fmt.Errorf("telegram upload %q: response had no document", name)
	}
	return &UploadResult{MessageID: sent.MessageID, FileID: sent.Document.FileID}, nil
}

func (c *Client) Delete(ctx context.Context, messageID int) error {
	release := c.acquire()
	defer release()

	_, err := c.api.Request(tgbotapi.NewDeleteMessage(c.chatID, messageID))
	if err != nil {
		return fmt.Errorf("telegram delete message %d: %w", messageID, err)
	}
	return nil
}

func (c *Client) Download(ctx context.Context, fileID string) ([]byte, error) {
	release := c.acquire()
	defer release()

	f, err := c.api.GetFile(tgbotapi.FileConfig{FileID: fileID})
	if err != nil {
		return nil, fmt.Errorf("telegram GetFile %q: %w", fileID, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.Link(c.api.Token), nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("telegram download %q: %w", fileID, err)
	}
	defer resp.Body.Close()

	var buf bytes.Buffer
	if _, err := io.Copy(&buf, resp.Body); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
