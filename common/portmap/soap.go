package portmap

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"net/http"

	E "github.com/sagernet/sing/common/exceptions"
)

type mappingRequest struct {
	RemoteHost   string `xml:"NewRemoteHost"`
	ExternalPort uint16 `xml:"NewExternalPort"`
	Protocol     string `xml:"NewProtocol"`
	*mappingParameters
}

type mappingParameters struct {
	InternalPort   uint16 `xml:"NewInternalPort"`
	InternalClient string `xml:"NewInternalClient"`
	Enabled        int    `xml:"NewEnabled"`
	Description    string `xml:"NewPortMappingDescription"`
	Lifetime       uint32 `xml:"NewLeaseDuration"`
}

type actionResult struct {
	XMLName          xml.Name
	ExternalIP       string `xml:"NewExternalIPAddress"`
	ReservedPort     uint16 `xml:"NewReservedPort"`
	ErrorCode        int    `xml:"detail>UPnPError>errorCode"`
	ErrorDescription string `xml:"detail>UPnPError>errorDescription"`
}

func (s *gatewayService) call(ctx context.Context, action string, args *mappingRequest) (actionResult, error) {
	var envelope struct {
		XMLName   xml.Name `xml:"s:Envelope"`
		Namespace string   `xml:"xmlns:s,attr"`
		Encoding  string   `xml:"s:encodingStyle,attr"`
		Body      struct {
			Action struct {
				XMLName xml.Name
				Service string `xml:"xmlns:u,attr"`
				*mappingRequest
			}
		} `xml:"s:Body"`
	}
	envelope.Namespace = "http://schemas.xmlsoap.org/soap/envelope/"
	envelope.Encoding = "http://schemas.xmlsoap.org/soap/encoding/"
	envelope.Body.Action.XMLName.Local = "u:" + action
	envelope.Body.Action.Service = s.serviceType
	envelope.Body.Action.mappingRequest = args
	body, err := xml.Marshal(envelope)
	if err != nil {
		return actionResult{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.controlURL, bytes.NewReader(body))
	if err != nil {
		return actionResult{}, err
	}
	request.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	request.Header.Set("SOAPAction", `"`+s.serviceType+"#"+action+`"`)
	response, err := s.client.Do(request)
	if err != nil {
		return actionResult{}, err
	}
	defer response.Body.Close()
	var result struct {
		Body struct {
			Result actionResult `xml:",any"`
		} `xml:"Body"`
	}
	err = xml.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&result)
	if err != nil {
		return actionResult{}, err
	}
	value := result.Body.Result
	if value.XMLName.Local == "Fault" {
		return value, E.New("UPnP error ", value.ErrorCode, ": ", value.ErrorDescription)
	}
	if response.StatusCode != http.StatusOK || value.XMLName.Local != action+"Response" {
		return actionResult{}, E.New("unexpected ", action, " response: ", response.Status)
	}
	return value, nil
}
