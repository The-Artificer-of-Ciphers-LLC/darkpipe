// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package autoconfig

import (
	"bytes"
	"fmt"
	"text/template"

	"github.com/darkpipe/darkpipe/profiles/pkg/provisioning"
)

const autoconfigTemplateSrc = `<?xml version="1.0" encoding="UTF-8"?>
<clientConfig version="1.1">
  <emailProvider id="{{.Domain}}">
    <domain>{{.Domain}}</domain>
    <displayName>{{.Domain}}</displayName>
    <displayShortName>{{.Domain}}</displayShortName>
    <incomingServer type="imap">
      <hostname>{{.Mail.IMAP.Hostname}}</hostname>
      <port>{{.Mail.IMAP.Port}}</port>
      <socketType>{{.Mail.IMAP.Security}}</socketType>
      <authentication>password-cleartext</authentication>
      <username>%EMAILADDRESS%</username>
    </incomingServer>
    <outgoingServer type="smtp">
      <hostname>{{.Mail.SMTP.Hostname}}</hostname>
      <port>{{.Mail.SMTP.Port}}</port>
      <socketType>{{.Mail.SMTP.Security}}</socketType>
      <authentication>password-cleartext</authentication>
      <username>%EMAILADDRESS%</username>
    </outgoingServer>
  </emailProvider>
</clientConfig>`

var autoconfigTmpl = template.Must(template.New("autoconfig").Parse(autoconfigTemplateSrc))

// AutoconfigData contains the data for generating Mozilla autoconfig XML.
type AutoconfigData struct {
	Domain       string
	MailHostname string
	Mail         provisioning.MailSettings
}

// GenerateAutoconfig generates Mozilla/Thunderbird autoconfig XML.
// This should be served at:
// - /.well-known/autoconfig/mail/config-v1.1.xml
// - autoconfig.<domain>/mail/config-v1.1.xml
func GenerateAutoconfig(domain, mailHostname string) ([]byte, error) {
	data := AutoconfigData{
		Domain:       domain,
		MailHostname: mailHostname,
		Mail:         provisioning.DefaultMailSettings(mailHostname),
	}

	var buf bytes.Buffer
	if err := autoconfigTmpl.Execute(&buf, data); err != nil {
		return nil, fmt.Errorf("execute template: %w", err)
	}

	return buf.Bytes(), nil
}
