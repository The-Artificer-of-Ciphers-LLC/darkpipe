// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later


package autodiscover

import (
	"encoding/xml"
	"fmt"
	"net/mail"
	"strings"

	"github.com/darkpipe/darkpipe/profiles/pkg/provisioning"
)

type autodiscoverRequest struct {
	XMLName xml.Name `xml:"Autodiscover"`
	Request struct {
		EMailAddress string `xml:"EMailAddress"`
	} `xml:"Request"`
}

type autodiscoverResponseDoc struct {
	XMLName  xml.Name            `xml:"Autodiscover"`
	Xmlns    string              `xml:"xmlns,attr"`
	Response autodiscoverRespElt `xml:"Response"`
}

type autodiscoverRespElt struct {
	Xmlns   string                  `xml:"xmlns,attr"`
	Account autodiscoverAccountElt  `xml:"Account"`
}

type autodiscoverAccountElt struct {
	AccountType string                    `xml:"AccountType"`
	Action      string                    `xml:"Action"`
	Protocols   []autodiscoverProtocolElt `xml:"Protocol"`
}

type autodiscoverProtocolElt struct {
	Type           string `xml:"Type"`
	Server         string `xml:"Server"`
	Port           int    `xml:"Port"`
	DomainRequired string `xml:"DomainRequired"`
	LoginName      string `xml:"LoginName"`
	SPA            string `xml:"SPA"`
	SSL            string `xml:"SSL,omitempty"`
	Encryption     string `xml:"Encryption,omitempty"`
	AuthRequired   string `xml:"AuthRequired"`
	UsePOPAuth     string `xml:"UsePOPAuth,omitempty"`
	SMTPLast       string `xml:"SMTPLast,omitempty"`
}

// AutodiscoverData contains the data for generating Outlook autodiscover XML.
type AutodiscoverData struct {
	Email        string
	MailHostname string
}

// ValidateEmail checks that raw is a valid bare email address without XML or control characters.
func ValidateEmail(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("email address is empty")
	}
	if strings.ContainsAny(trimmed, "<>&\"'\r\n\t") {
		return "", fmt.Errorf("email address contains invalid characters")
	}
	addr, err := mail.ParseAddress(trimmed)
	if err != nil || addr.Address != trimmed || !strings.Contains(addr.Address, "@") {
		return "", fmt.Errorf("invalid email address")
	}
	return addr.Address, nil
}

// ExtractEmailFromRequest decodes an Outlook Autodiscover XML request and validates the email address.
func ExtractEmailFromRequest(body []byte) (string, error) {
	if len(strings.TrimSpace(string(body))) == 0 {
		return "", nil
	}
	var req autodiscoverRequest
	if err := xml.Unmarshal(body, &req); err != nil {
		return "", fmt.Errorf("decode autodiscover request: %w", err)
	}
	if strings.TrimSpace(req.Request.EMailAddress) == "" {
		return "", nil
	}
	return ValidateEmail(req.Request.EMailAddress)
}

// GenerateAutodiscover generates Microsoft Outlook autodiscover XML.
// This should be served at:
// - autodiscover.<domain>/autodiscover/autodiscover.xml
func GenerateAutodiscover(email, mailHostname string) ([]byte, error) {
	if email != "" {
		validEmail, err := ValidateEmail(email)
		if err != nil {
			return nil, err
		}
		email = validEmail
	}

	mailSettings := provisioning.DefaultMailSettings(mailHostname)

	doc := autodiscoverResponseDoc{
		Xmlns: "http://schemas.microsoft.com/exchange/autodiscover/responseschema/2006",
		Response: autodiscoverRespElt{
			Xmlns: "http://schemas.microsoft.com/exchange/autodiscover/outlook/responseschema/2006a",
			Account: autodiscoverAccountElt{
				AccountType: "email",
				Action:      "settings",
				Protocols: []autodiscoverProtocolElt{
					{
						Type:           "IMAP",
						Server:         mailSettings.IMAP.Hostname,
						Port:           mailSettings.IMAP.Port,
						DomainRequired: "off",
						LoginName:      email,
						SPA:            "off",
						SSL:            "on",
						AuthRequired:   "on",
					},
					{
						Type:           "SMTP",
						Server:         mailSettings.SMTP.Hostname,
						Port:           mailSettings.SMTP.Port,
						DomainRequired: "off",
						LoginName:      email,
						SPA:            "off",
						Encryption:     "TLS",
						AuthRequired:   "on",
						UsePOPAuth:     "on",
						SMTPLast:       "off",
					},
				},
			},
		},
	}

	out, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal autodiscover xml: %w", err)
	}

	return append([]byte("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n"), out...), nil
}
