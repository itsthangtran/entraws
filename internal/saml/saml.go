// Package saml builds the login address and reads the AWS roles from the response.
package saml

import (
	"bytes"
	"compress/flate"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/itsthangtran/entraws/internal/usererr"
)

const roleAttribute = "https://aws.amazon.com/SAML/Attributes/Role"

type Role struct {
	RoleARN      string
	PrincipalARN string
}

// LoginURL asks Entra ID for a response to the request with this id.
func LoginURL(tenantID, appIDURI, id string, now time.Time) (string, error) {
	escape := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	var compressed bytes.Buffer
	writer, err := flate.NewWriter(&compressed, flate.DefaultCompression)
	if err != nil {
		return "", err
	}
	_, err = fmt.Fprintf(writer,
		`<samlp:AuthnRequest xmlns:samlp="urn:oasis:names:tc:SAML:2.0:protocol" ID="id%s" Version="2.0" IssueInstant="%s" IsPassive="false" AssertionConsumerServiceURL="https://signin.aws.amazon.com/saml">`+
			`<Issuer xmlns="urn:oasis:names:tc:SAML:2.0:assertion">%s</Issuer>`+
			`<samlp:NameIDPolicy Format="urn:oasis:names:tc:SAML:1.1:nameid-format:emailAddress"/></samlp:AuthnRequest>`,
		escape.Replace(id), now.UTC().Format("2006-01-02T15:04:05.000Z"), escape.Replace(appIDURI))
	if err != nil {
		return "", err
	}
	if err := writer.Close(); err != nil {
		return "", err
	}
	request := url.QueryEscape(base64.StdEncoding.EncodeToString(compressed.Bytes()))
	return "https://login.microsoftonline.com/" + tenantID + "/saml2?SAMLRequest=" + request, nil
}

// DecodeBase64 is as tolerant as a browser form needs: it accepts the URL-safe
// alphabet, skips line breaks and other characters, and needs no padding.
func DecodeBase64(text string) []byte {
	text, _, _ = strings.Cut(text, "=")
	compact := strings.Map(func(r rune) rune {
		switch {
		case r == '-':
			return '+'
		case r == '_':
			return '/'
		case r == '+', r == '/', '0' <= r && r <= '9', 'A' <= r && r <= 'Z', 'a' <= r && r <= 'z':
			return r
		}
		return -1
	}, text)
	// The only possible error is a cut last byte. The bytes before it are good.
	decoded, _ := base64.RawStdEncoding.DecodeString(compact)
	return decoded
}

// ParseRoles returns the roles it can read. A broken response has none.
func ParseRoles(samlResponse string) []Role {
	var roles []Role
	var value strings.Builder
	inRoles, inValue := false, false
	decoder := xml.NewDecoder(bytes.NewReader(DecodeBase64(samlResponse)))
	for {
		token, err := decoder.Token()
		if err != nil {
			return roles
		}
		switch token := token.(type) {
		case xml.StartElement:
			switch token.Name.Local {
			case "Attribute":
				inRoles = isRoleAttribute(token)
			case "AttributeValue":
				inValue = inRoles
				value.Reset()
			}
		case xml.CharData:
			if inValue {
				value.Write(token)
			}
		case xml.EndElement:
			switch token.Name.Local {
			case "Attribute":
				inRoles = false
			case "AttributeValue":
				if role, ok := parseRole(value.String()); inValue && ok {
					roles = append(roles, role)
				}
				inValue = false
			}
		}
	}
}

func isRoleAttribute(element xml.StartElement) bool {
	for _, attribute := range element.Attr {
		if attribute.Name.Local == "Name" {
			return attribute.Value == roleAttribute
		}
	}
	return false
}

// parseRole accepts the two ARNs in either order.
func parseRole(value string) (Role, bool) {
	var role Role
	for arn := range strings.SplitSeq(value, ",") {
		arn = strings.TrimSpace(arn)
		if role.RoleARN == "" && strings.Contains(arn, ":role/") {
			role.RoleARN = arn
		}
		if role.PrincipalARN == "" && strings.Contains(arn, ":saml-provider/") {
			role.PrincipalARN = arn
		}
	}
	return role, role.RoleARN != "" && role.PrincipalARN != ""
}

// ChooseRole picks the configured role, or the only one when none is configured.
func ChooseRole(roles []Role, configuredARN string) (Role, error) {
	if len(roles) == 0 {
		return Role{}, usererr.New("Entra ID returned no AWS role")
	}
	if configuredARN == "" && len(roles) == 1 {
		return roles[0], nil
	}
	lines := make([]string, len(roles))
	for i, role := range roles {
		if role.RoleARN == configuredARN {
			return role, nil
		}
		lines[i] = "  " + role.RoleARN
	}
	list := strings.Join(lines, "\n")
	if configuredARN != "" {
		return Role{}, usererr.New("Entra ID did not offer %s. Available roles:\n%s", configuredARN, list)
	}
	return Role{}, usererr.New("Entra ID offers several roles:\n%s\nAdd one to the profile in your AWS config file:\nazure_default_role_arn = <arn>", list)
}
