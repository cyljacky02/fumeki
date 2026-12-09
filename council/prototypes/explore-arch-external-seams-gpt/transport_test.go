package probe

import (
 "context"
 "errors"
 "fmt"
 "io"
 "net/http"
 "strings"
 "testing"
 "time"

 "github.com/Azure/azure-sdk-for-go/sdk/azcore"
 "github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
 abs "github.com/microsoft/kiota-abstractions-go"
 az "github.com/microsoft/kiota-authentication-azure-go"
 kh "github.com/microsoft/kiota-http-go"
 js "github.com/microsoft/kiota-serialization-json-go"
 core "github.com/microsoftgraph/msgraph-sdk-go-core"
 "github.com/microsoftgraph/msgraph-sdk-go/models/odataerrors"
)

type transport func(*http.Request) (*http.Response, error)
func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type credential struct { calls int; fail bool }
func (c *credential) GetToken(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error) {
 c.calls++
 if c.fail { return azcore.AccessToken{}, errors.New("local auth required") }
 return azcore.AccessToken{Token:"synthetic", ExpiresOn:time.Now().Add(-time.Hour)}, nil
}

func TestGraphTransportSeam(t *testing.T) {
 for _, tc := range []struct { name string; status int; code string; retry, challenge, tokenFails bool; wantHTTP, wantAuth int }{
  {"visible 429", 429, "TooManyRequests", false, false, false, 1, 1},
  {"middleware 429", 429, "TooManyRequests", true, false, false, 2, 1},
  {"410 reset", 410, "Gone", true, false, false, 1, 1},
  {"400 expired cursor", 400, "syncStateNotFound", true, false, false, 1, 1},
  {"plain 401", 401, "InvalidAuthenticationToken", true, false, false, 1, 1},
  {"claims challenge", 401, "InvalidAuthenticationToken", true, true, false, 2, 2},
  {"403", 403, "ErrorAccessDenied", true, false, false, 1, 1},
  {"token acquisition failure", 200, "", true, false, true, 0, 1},
 } {
  t.Run(tc.name, func(t *testing.T) {
   cred := &credential{fail:tc.tokenFails}
   auth, err := az.NewAzureIdentityAuthenticationProviderWithScopesAndValidHosts(cred, []string{"Mail.Read"}, []string{"graph.microsoft.com"})
   if err != nil {t.Fatal(err)}
   calls := 0
   var dates []time.Time
   base := transport(func(req *http.Request) (*http.Response,error) {
    calls++
    dates=append(dates,time.Now())
    if req.Header.Get("Authorization") != "Bearer synthetic" || req.Header.Get("Prefer") != `IdType="ImmutableId"` || req.URL.RawQuery != "$skiptoken=opaque%2Bfake" {t.Fatal("unexpected request")}
    header:=http.Header{"Content-Type":[]string{"application/json"}}
    status, body := http.StatusNoContent, ""
    if calls==1 {
     status,body=tc.status,fmt.Sprintf(`{"error":{"code":%q,"message":"injected"}}`,tc.code)
     switch status {
     case 429: header.Set("Retry-After","1")
     case 410: header.Set("Location","https://graph.microsoft.com/v1.0/me/mailFolders/f/messages/delta?$deltatoken=")
     case 401: if tc.challenge {header.Set("WWW-Authenticate",`Bearer claims="e30="`)}
     }
    }
    return &http.Response{StatusCode:status, Header:header, ContentLength:int64(len(body)), Body:io.NopCloser(strings.NewReader(body)),Request:req},nil
   })
   var wire http.RoundTripper = base
   if tc.retry {wire = kh.NewCustomTransportWithParentTransport(base,kh.NewRetryHandler())}
   ad, err := core.NewGraphRequestAdapterBaseWithParseNodeFactoryAndSerializationWriterFactoryAndHttpClient(auth, core.GraphClientOptions{}, js.NewJsonParseNodeFactory(), nil, &http.Client{Transport:wire})
   if err != nil {t.Fatal(err)}
   req:=abs.NewRequestInformation()
   req.Method=abs.GET
   req.UrlTemplate="{+baseurl}" 
   req.PathParameters["request-raw-url"]="https://graph.microsoft.com/v1.0/me/mailFolders/f/messages/delta?$skiptoken=opaque%2Bfake"
   req.Headers.Add("Prefer",`IdType="ImmutableId"`)
   err=ad.SendNoContent(context.Background(),req,abs.ErrorMappings{"4XX":odataerrors.CreateODataErrorFromDiscriminatorValue})
   if calls != tc.wantHTTP || cred.calls != tc.wantAuth {t.Fatalf("wire=%d token=%d error=%v",calls,cred.calls,err)}
   if tc.tokenFails {
    if err==nil || !strings.Contains(err.Error(),"local auth required") {t.Fatalf("error=%v",err)}
    t.Logf("wire=%d token=%d error=%v",calls,cred.calls,err)
   } else if calls == 2 {
    if err!=nil {t.Fatal(err)}
    d:=dates[1].Sub(dates[0])
    if tc.status==429 && d<time.Second {t.Fatalf("retry too soon: %v",d)}
    t.Logf("wire=%d token=%d delay=%v final=204",calls,cred.calls,d)
   } else {
    var e *odataerrors.ODataError
    if !errors.As(err,&e) || e.GetStatusCode()!=tc.status || *e.GetErrorEscaped().GetCode()!=tc.code {t.Fatalf("error=%v",err)}
    t.Logf("wire=%d token=%d status=%d code=%s retry=%v location=%v",calls,cred.calls,e.GetStatusCode(),tc.code,e.GetResponseHeaders().Get("Retry-After"),e.GetResponseHeaders().Get("Location"))
   }
  })
 }
}
