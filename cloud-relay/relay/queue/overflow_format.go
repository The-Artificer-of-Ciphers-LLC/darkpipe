// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package queue

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"filippo.io/age"
)

const (
	overflowMagic   = "DPQ1"
	overflowVersion = 1
)

type overflowMetadata struct {
	Version    int       `json:"v"`
	ID         string    `json:"id"`
	From       string    `json:"from"`
	To         []string  `json:"to"`
	EnqueuedAt time.Time `json:"enqueued_at"`
	Checksum   uint32    `json:"checksum"`
	Size       int64     `json:"size"`
}

// packOverflowObject wraps age-encrypted metadata and the already age-encrypted
// message payload into the DPQ1 overflow container format:
//   [4B "DPQ1"][4B uint32 big-endian metaLen][age(metadataJSON)][msg.EncryptedData]
func packOverflowObject(msg *QueuedMessage, recipient age.Recipient) ([]byte, error) {
	if msg == nil {
		return nil, errors.New("nil message")
	}

	meta := overflowMetadata{
		Version:    overflowVersion,
		ID:         msg.ID,
		From:       msg.From,
		To:         msg.To,
		EnqueuedAt: msg.EnqueuedAt,
		Checksum:   msg.Checksum,
		Size:       msg.Size,
	}

	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return nil, fmt.Errorf("marshal overflow metadata: %w", err)
	}

	encryptedMeta, _, err := Encrypt(metaJSON, recipient)
	if err != nil {
		return nil, fmt.Errorf("encrypt overflow metadata: %w", err)
	}

	out := make([]byte, 8+len(encryptedMeta)+len(msg.EncryptedData))
	copy(out[0:4], overflowMagic)
	binary.BigEndian.PutUint32(out[4:8], uint32(len(encryptedMeta)))
	copy(out[8:8+len(encryptedMeta)], encryptedMeta)
	copy(out[8+len(encryptedMeta):], msg.EncryptedData)

	return out, nil
}

// unpackOverflowObject parses a DPQ1 container, decrypts its metadata, and
// returns the metadata along with the raw age-encrypted message body.
// Legacy objects without the DPQ1 magic are returned as-is with isDPQ1=false.
func unpackOverflowObject(data []byte, identity age.Identity) (*overflowMetadata, []byte, bool, error) {
	if len(data) < 4 || string(data[:4]) != overflowMagic {
		return nil, data, false, nil
	}

	if len(data) < 8 {
		return nil, nil, true, errors.New("truncated DPQ1 header")
	}

	metaLen := binary.BigEndian.Uint32(data[4:8])
	if uint64(metaLen) > uint64(len(data)-8) {
		return nil, nil, true, fmt.Errorf("invalid DPQ1 metadata length: %d", metaLen)
	}

	encryptedMeta := data[8 : 8+metaLen]
	encryptedBody := data[8+metaLen:]

	r, err := age.Decrypt(bytes.NewReader(encryptedMeta), identity)
	if err != nil {
		return nil, nil, true, fmt.Errorf("decrypt overflow metadata: %w", err)
	}

	metaJSON, err := io.ReadAll(r)
	if err != nil {
		return nil, nil, true, fmt.Errorf("read overflow metadata: %w", err)
	}

	var meta overflowMetadata
	if err := json.Unmarshal(metaJSON, &meta); err != nil {
		return nil, nil, true, fmt.Errorf("unmarshal overflow metadata: %w", err)
	}
	if meta.Version != overflowVersion {
		return nil, nil, true, fmt.Errorf("unsupported DPQ1 metadata version: %d", meta.Version)
	}
	if meta.ID == "" {
		return nil, nil, true, errors.New("empty message ID in DPQ1 metadata")
	}

	return &meta, encryptedBody, true, nil
}
