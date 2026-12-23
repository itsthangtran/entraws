package saml

import (
	"compress/flate"
	"encoding/base64"
	"errors"
	"io"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/itsthangtran/entraws/internal/usererr"
)

const (
	tenant   = "00000000-0000-0000-0000-000000000000"
	provider = "arn:aws:iam::123456789012:saml-provider/entra"
	dev      = "arn:aws:iam::123456789012:role/dev"
	ops      = "arn:aws:iam::123456789012:role/ops"
)

func encode(xml string) string { return base64.StdEncoding.EncodeToString([]byte(xml)) }

func TestBuildsALoginURLThatDecodesToTheRequest(t *testing.T) {
	now := time.Date(2026, 1, 2, 10, 4, 5, 0, time.FixedZone("ICT", 7*3600))
	text, err := LoginURL(tenant, "https://example.com/?a=1&b=2", "abc", now)
	if err != nil {
		t.Fatal(err)
	}
	address, err := url.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	if got := address.Scheme + "://" + address.Host + address.Path; got != "https://login.microsoftonline.com/"+tenant+"/saml2" {
		t.Fatalf("got %s", got)
	}
	compressed, err := base64.StdEncoding.DecodeString(address.Query().Get("SAMLRequest"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(flate.NewReader(strings.NewReader(string(compressed))))
	if err != nil {
		t.Fatal(err)
	}
	want := `<samlp:AuthnRequest xmlns:samlp="urn:oasis:names:tc:SAML:2.0:protocol" ID="idabc" Version="2.0" IssueInstant="2026-01-02T03:04:05.000Z" IsPassive="false" AssertionConsumerServiceURL="https://signin.aws.amazon.com/saml"><Issuer xmlns="urn:oasis:names:tc:SAML:2.0:assertion">https://example.com/?a=1&amp;b=2</Issuer><samlp:NameIDPolicy Format="urn:oasis:names:tc:SAML:1.1:nameid-format:emailAddress"/></samlp:AuthnRequest>`
	if string(got) != want {
		t.Fatalf("got %s", got)
	}
}

const unprefixed = `<AttributeStatement><Attribute Name="https://aws.amazon.com/SAML/Attributes/RoleSessionName"><AttributeValue>me</AttributeValue></Attribute><Attribute Name="https://aws.amazon.com/SAML/Attributes/Role"><AttributeValue>` + dev + `,` + provider + `</AttributeValue><AttributeValue> ` + provider + ` , ` + ops + ` </AttributeValue></Attribute></AttributeStatement>`

func TestReadsRolesFromAnUnprefixedDocumentInEitherARNOrder(t *testing.T) {
	want := []Role{{dev, provider}, {ops, provider}}
	if got := ParseRoles(encode(unprefixed)); !slices.Equal(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestReadsRolesFromAPrefixedDocumentInAnyAttributeOrder(t *testing.T) {
	xml := `<saml:Attribute FriendlyName="Role" NameFormat='uri' Name='https://aws.amazon.com/SAML/Attributes/Role'>` + "\n" +
		`<saml:AttributeValue xsi:type="xs:string">` + dev + `,` + provider + `</saml:AttributeValue>` + "\n</saml:Attribute>"
	if got := ParseRoles(encode(xml)); !slices.Equal(got, []Role{{dev, provider}}) {
		t.Fatalf("got %v", got)
	}
}

func TestReadsBase64WithLineBreaksAndWithoutPadding(t *testing.T) {
	// Three lengths, so that at least two of them need padding.
	for _, extra := range []string{"", " ", "  "} {
		var wrapped strings.Builder
		for chunk := range slices.Chunk([]byte(strings.TrimRight(encode(unprefixed+extra), "=")), 76) {
			wrapped.Write(chunk)
			wrapped.WriteString("\r\n")
		}
		if got := ParseRoles(wrapped.String()); len(got) != 2 {
			t.Fatalf("got %v", got)
		}
	}
}

func TestChoosesARole(t *testing.T) {
	devRole, opsRole := Role{dev, provider}, Role{ops, provider}
	for _, good := range []struct {
		roles      []Role
		configured string
		want       Role
	}{
		{[]Role{devRole, opsRole}, ops, opsRole},
		{[]Role{devRole}, "", devRole},
	} {
		if got, err := ChooseRole(good.roles, good.configured); err != nil || got != good.want {
			t.Errorf("got %v, %v", got, err)
		}
	}
	for _, bad := range []struct {
		roles      []Role
		configured string
		parts      []string
	}{
		{[]Role{devRole}, ops, []string{dev}},
		{[]Role{devRole, opsRole}, "", []string{dev, ops, "azure_default_role_arn = <arn>"}},
		{nil, dev, []string{"Entra ID returned no AWS role"}},
	} {
		_, err := ChooseRole(bad.roles, bad.configured)
		var shown *usererr.Error
		if !errors.As(err, &shown) {
			t.Fatalf("got %v", err)
		}
		for _, part := range bad.parts {
			if !strings.Contains(shown.Error(), part) {
				t.Errorf("%q does not contain %q", shown, part)
			}
		}
	}
}
