package onvif

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"
)

const (
	nsWSNT                   = "http://docs.oasis-open.org/wsn/b-2"
	nsWSA                    = "http://www.w3.org/2005/08/addressing"
	unsubscribeTimeout       = 3 * time.Second
	defaultRenewInterval     = 25 * time.Second
	brokenPullPointThreshold = 3
	brokenPullQuickWindow    = 2 * time.Second
	maxEventClockDrift       = 5 * time.Minute
)

// ErrPullPointBroken indicates the camera repeatedly closed PullMessages
// connections with an empty response without ever returning a valid payload
// (observed on Tapo C120 FW 1.9.3). Callers should stop polling PullPoint and
// fall back to another event source.
var ErrPullPointBroken = errors.New("onvif: camera closed PullMessages with empty response")

// MotionEvent represents a motion or smart-analytics state transition reported
// by ONVIF PullPoint events.
type MotionEvent struct {
	Active     bool
	Kind       string // "motion" | "person" | "smart" | "line_cross" | "intrusion" | "tamper"
	Rule       string
	Topic      string
	OccurredAt time.Time
}

type createPullPointEnvelope struct {
	Body struct {
		Response struct {
			SubscriptionReference struct {
				Address string `xml:"Address"`
			} `xml:"SubscriptionReference"`
		} `xml:"CreatePullPointSubscriptionResponse"`
	} `xml:"Body"`
}

type pullMessagesEnvelope struct {
	Body struct {
		Response struct {
			Messages []pullNotificationMessage `xml:"NotificationMessage"`
		} `xml:"PullMessagesResponse"`
	} `xml:"Body"`
}

type simpleItem struct {
	Name  string `xml:"Name,attr"`
	Value string `xml:"Value,attr"`
}

type pullNotificationMessage struct {
	Topic   string `xml:"Topic"`
	Message struct {
		Inner struct {
			UtcTime string `xml:"UtcTime,attr"`
			Source  struct {
				SimpleItems []simpleItem `xml:"SimpleItem"`
			} `xml:"Source"`
			Data struct {
				SimpleItems []simpleItem `xml:"SimpleItem"`
			} `xml:"Data"`
		} `xml:"Message"`
	} `xml:"Message"`
}

type pullPointSubscription struct {
	address      string
	refParamsXML string
}

// SubscribeMotion creates an ONVIF PullPoint subscription, polls PullMessages
// until ctx is canceled, invokes onEvent for motion and smart-analytics state
// transitions, and sends Unsubscribe before returning (unless the PullPoint
// endpoint is detected as broken).
func (c *Client) SubscribeMotion(ctx context.Context, onEvent func(MotionEvent)) error {
	ep, err := c.ensureServices(ctx)
	if err != nil {
		return err
	}
	if ep.events == "" {
		return errors.New("onvif device does not advertise an Events service")
	}

	sub, err := c.createPullPointSubscription(ctx, ep.events)
	if err != nil {
		return err
	}
	shouldUnsubscribe := true
	defer func() {
		if shouldUnsubscribe {
			c.unsubscribePullPoint(ctx, sub)
		}
	}()

	var state motionState
	renewEvery := c.effectiveRenewInterval()
	lastRenew := c.now()
	everSucceeded := false
	consecutiveQuickEOF := 0

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		if c.now().Sub(lastRenew) >= renewEvery {
			if err := c.renewPullPoint(ctx, sub); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return fmt.Errorf("onvif pullpoint renew: %w", err)
			}
			lastRenew = c.now()
		}

		pullStart := time.Now()
		msgs, err := c.pullMessages(ctx, sub)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !everSucceeded && time.Since(pullStart) < brokenPullQuickWindow && isEmptyPullEOF(err) {
				consecutiveQuickEOF++
				if consecutiveQuickEOF >= brokenPullPointThreshold {
					shouldUnsubscribe = false
					return ErrPullPointBroken
				}
				continue
			}
			return err
		}

		everSucceeded = true
		consecutiveQuickEOF = 0
		state.dispatch(msgs, c.now().UTC(), c.ClockOffset(), onEvent)
	}
}

func isEmptyPullEOF(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

type motionStateKey struct {
	kind  string
	topic string
}

type motionState struct {
	activeByKey map[motionStateKey]bool
}

func (s *motionState) dispatch(msgs []pullNotificationMessage, now time.Time, clockOffset time.Duration, onEvent func(MotionEvent)) {
	for _, msg := range msgs {
		ev, ok := parseMotionNotification(msg, now, clockOffset)
		if !ok {
			continue
		}
		if s.activeByKey == nil {
			s.activeByKey = make(map[motionStateKey]bool)
		}
		key := motionStateKey{kind: ev.Kind, topic: ev.Topic}
		prev, seen := s.activeByKey[key]
		if !seen || ev.Active != prev {
			s.activeByKey[key] = ev.Active
			if onEvent != nil {
				onEvent(ev)
			}
		}
	}
}

func (c *Client) effectiveRenewInterval() time.Duration {
	if c.renewInterval > 0 {
		return c.renewInterval
	}
	return defaultRenewInterval
}

func (c *Client) createPullPointSubscription(ctx context.Context, eventsURL string) (pullPointSubscription, error) {
	body := `<tev:CreatePullPointSubscription xmlns:tev="` + nsEvents + `">` +
		`<tev:InitialTerminationTime>PT60S</tev:InitialTerminationTime>` +
		`</tev:CreatePullPointSubscription>`

	respBody, err := c.callSOAPRawWithOptions(ctx, eventsURL, nsEvents+"/EventPortType/CreatePullPointSubscriptionRequest", "", body, true)
	if err != nil {
		return pullPointSubscription{}, err
	}

	var resp createPullPointEnvelope
	if err := xml.Unmarshal(respBody, &resp); err != nil {
		return pullPointSubscription{}, fmt.Errorf("decode onvif soap response: %w", err)
	}

	addr := c.rewriteEndpointURL(resp.Body.Response.SubscriptionReference.Address)
	if addr == "" {
		return pullPointSubscription{}, errors.New("onvif: empty pullpoint subscription address")
	}
	return pullPointSubscription{
		address:      addr,
		refParamsXML: extractReferenceParametersXML(respBody),
	}, nil
}

func (c *Client) pullMessages(ctx context.Context, sub pullPointSubscription) ([]pullNotificationMessage, error) {
	body := `<tev:PullMessages xmlns:tev="` + nsEvents + `">` +
		`<tev:Timeout>PT5S</tev:Timeout>` +
		`<tev:MessageLimit>16</tev:MessageLimit>` +
		`</tev:PullMessages>`

	var resp pullMessagesEnvelope
	if err := c.callSOAPWithHeader(ctx, sub.address, nsEvents+"/PullPointSubscription/PullMessagesRequest", sub.refParamsXML, body, &resp); err != nil {
		return nil, err
	}
	return resp.Body.Response.Messages, nil
}

func (c *Client) renewPullPoint(ctx context.Context, sub pullPointSubscription) error {
	body := `<wsnt:Renew xmlns:wsnt="` + nsWSNT + `">` +
		`<wsnt:TerminationTime>PT60S</wsnt:TerminationTime>` +
		`</wsnt:Renew>`
	return c.callSOAPWithHeader(ctx, sub.address, nsWSNT+"/RenewRequest", sub.refParamsXML, body, nil)
}

func (c *Client) unsubscribePullPoint(parent context.Context, sub pullPointSubscription) {
	unsubCtx, cancel := context.WithTimeout(context.WithoutCancel(parent), unsubscribeTimeout)
	defer cancel()

	body := `<wsnt:Unsubscribe xmlns:wsnt="` + nsWSNT + `"/>`
	_ = c.callSOAPWithHeader(unsubCtx, sub.address, nsWSNT+"/UnsubscribeRequest", sub.refParamsXML, body, nil)
}

func parseMotionNotification(msg pullNotificationMessage, now time.Time, clockOffset time.Duration) (MotionEvent, bool) {
	topic := strings.TrimSpace(msg.Topic)
	rule := extractNotificationRule(msg.Message.Inner.Source.SimpleItems)

	for _, item := range msg.Message.Inner.Data.SimpleItems {
		kind, matched := classifyNotificationKind(item.Name, topic)
		if !matched {
			continue
		}
		active, ok := parseBoolValue(item.Value)
		if !ok {
			continue
		}
		occurredAt := sanitizeNotificationTimestamp(msg.Message.Inner.UtcTime, now, clockOffset)
		return MotionEvent{
			Active:     active,
			Kind:       kind,
			Rule:       rule,
			Topic:      topic,
			OccurredAt: occurredAt,
		}, true
	}
	return MotionEvent{}, false
}

func sanitizeNotificationTimestamp(rawTime string, now time.Time, clockOffset time.Duration) time.Time {
	nowUTC := now.UTC()
	trimmed := strings.TrimSpace(rawTime)
	if trimmed == "" {
		return nowUTC
	}
	parsed, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		parsed, err = time.ParseInLocation("2006-01-02T15:04:05", trimmed, time.UTC)
		if err != nil {
			return nowUTC
		}
	}
	adjusted := parsed.UTC().Add(-clockOffset)
	if adjusted.IsZero() {
		return nowUTC
	}
	drift := nowUTC.Sub(adjusted)
	if drift < 0 {
		drift = -drift
	}
	if drift > maxEventClockDrift {
		return nowUTC
	}
	return adjusted
}

type xmlNSFrame struct {
	prefixToURI map[string]string
	uriToPrefix map[string]string
}

func pushXMLNSFrame(stack []xmlNSFrame, attrs []xml.Attr) []xmlNSFrame {
	var frame xmlNSFrame
	if len(stack) > 0 {
		top := stack[len(stack)-1]
		frame.prefixToURI = maps.Clone(top.prefixToURI)
		frame.uriToPrefix = maps.Clone(top.uriToPrefix)
	}
	if frame.prefixToURI == nil {
		frame.prefixToURI = make(map[string]string)
	}
	if frame.uriToPrefix == nil {
		frame.uriToPrefix = make(map[string]string)
	}
	for _, a := range attrs {
		if a.Name.Space == "xmlns" && a.Name.Local != "" {
			frame.prefixToURI[a.Name.Local] = a.Value
			frame.uriToPrefix[a.Value] = a.Name.Local
		}
	}
	return append(stack, frame)
}

// extractReferenceParametersXML extracts direct child elements of
// SubscriptionReference/ReferenceParameters from a CreatePullPointSubscription
// SOAP response, preserving ancestor namespace bindings and adding
// wsa:IsReferenceParameter="true" when not already present.
func extractReferenceParametersXML(respBody []byte) string {
	dec := xml.NewDecoder(bytes.NewReader(respBody))
	var (
		out            strings.Builder
		nsStack        []xmlNSFrame
		depth          int
		subRefDepth    int
		refParamsDepth int
	)

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			nsStack = pushXMLNSFrame(nsStack, t.Attr)
			if refParamsDepth > 0 {
				writeRefParamSubtree(&out, dec, t, nsStack, true)
				// writeRefParamSubtree consumed this element through its EndElement.
				nsStack = nsStack[:len(nsStack)-1]
				depth--
				continue
			}
			if subRefDepth == 0 && t.Name.Local == "SubscriptionReference" {
				subRefDepth = depth
			} else if subRefDepth > 0 && refParamsDepth == 0 && t.Name.Local == "ReferenceParameters" {
				refParamsDepth = depth
			}
		case xml.EndElement:
			if refParamsDepth == depth {
				refParamsDepth = 0
			}
			if subRefDepth == depth {
				subRefDepth = 0
			}
			if len(nsStack) > 0 {
				nsStack = nsStack[:len(nsStack)-1]
			}
			depth--
		}
	}
	return strings.TrimSpace(out.String())
}

func writeRefParamSubtree(out *strings.Builder, dec *xml.Decoder, start xml.StartElement, nsStack []xmlNSFrame, isRoot bool) {
	tagName := writeRefParamStartTag(out, start, nsStack[len(nsStack)-1], isRoot)

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			childStack := pushXMLNSFrame(nsStack, t.Attr)
			writeRefParamSubtree(out, dec, t, childStack, false)
		case xml.CharData:
			_ = xml.EscapeText(out, t)
		case xml.EndElement:
			out.WriteString("</")
			out.WriteString(tagName)
			out.WriteByte('>')
			return
		}
	}
	out.WriteString("</")
	out.WriteString(tagName)
	out.WriteByte('>')
}

func writeRefParamStartTag(out *strings.Builder, start xml.StartElement, frame xmlNSFrame, isRoot bool) string {
	declaredPrefix, declaredDefault, hasIsRefParam := inspectXMLAttrs(start.Attr)
	tagName, needDefaultNS, extraNS := resolveRefParamNamespaces(start, frame, declaredPrefix, declaredDefault, isRoot)

	addIsRefParam := isRoot && !hasIsRefParam
	wsaPrefix := "wsa"
	if addIsRefParam {
		if cur, ok := declaredPrefix["wsa"]; ok && cur != nsWSA {
			wsaPrefix = "wsa0"
		}
		if declaredPrefix[wsaPrefix] != nsWSA {
			extraNS[wsaPrefix] = nsWSA
		}
	}

	out.WriteByte('<')
	out.WriteString(tagName)
	if needDefaultNS != "" {
		writeXMLAttr(out, "xmlns", needDefaultNS)
	}
	writeXMLNSAttrs(out, start.Attr, extraNS)
	writeRegularXMLAttrs(out, start.Attr, frame)
	if addIsRefParam {
		writeXMLAttr(out, wsaPrefix+":IsReferenceParameter", "true")
	}
	out.WriteByte('>')
	return tagName
}

func inspectXMLAttrs(attrs []xml.Attr) (declaredPrefix map[string]string, declaredDefault string, hasIsRefParam bool) {
	declaredPrefix = make(map[string]string)
	for _, a := range attrs {
		switch {
		case a.Name.Space == "" && a.Name.Local == "xmlns":
			declaredDefault = a.Value
		case a.Name.Space == "xmlns" && a.Name.Local != "":
			declaredPrefix[a.Name.Local] = a.Value
		case a.Name.Local == "IsReferenceParameter":
			hasIsRefParam = true
		}
	}
	return declaredPrefix, declaredDefault, hasIsRefParam
}

func resolveRefParamNamespaces(
	start xml.StartElement,
	frame xmlNSFrame,
	declaredPrefix map[string]string,
	declaredDefault string,
	isRoot bool,
) (tagName, needDefaultNS string, extraNS map[string]string) {
	tagName = start.Name.Local
	extraNS = make(map[string]string)
	if start.Name.Space != "" {
		if prefix := frame.uriToPrefix[start.Name.Space]; prefix != "" {
			tagName = prefix + ":" + start.Name.Local
			if isRoot && declaredPrefix[prefix] != start.Name.Space {
				extraNS[prefix] = start.Name.Space
			}
		} else if isRoot && declaredDefault != start.Name.Space {
			needDefaultNS = start.Name.Space
		}
	}
	if !isRoot {
		return tagName, needDefaultNS, extraNS
	}
	for _, a := range start.Attr {
		if a.Name.Space == "" || a.Name.Space == "xmlns" {
			continue
		}
		if p := frame.uriToPrefix[a.Name.Space]; p != "" && declaredPrefix[p] != a.Name.Space {
			extraNS[p] = a.Name.Space
		}
	}
	return tagName, needDefaultNS, extraNS
}

func writeXMLNSAttrs(out *strings.Builder, attrs []xml.Attr, extraNS map[string]string) {
	for _, a := range attrs {
		switch {
		case a.Name.Space == "" && a.Name.Local == "xmlns":
			writeXMLAttr(out, "xmlns", a.Value)
		case a.Name.Space == "xmlns" && a.Name.Local != "":
			writeXMLAttr(out, "xmlns:"+a.Name.Local, a.Value)
		}
	}
	for _, p := range slices.Sorted(maps.Keys(extraNS)) {
		writeXMLAttr(out, "xmlns:"+p, extraNS[p])
	}
}

func writeRegularXMLAttrs(out *strings.Builder, attrs []xml.Attr, frame xmlNSFrame) {
	for _, a := range attrs {
		if a.Name.Space == "xmlns" || (a.Name.Space == "" && a.Name.Local == "xmlns") {
			continue
		}
		attrName := a.Name.Local
		if a.Name.Space != "" {
			if p := frame.uriToPrefix[a.Name.Space]; p != "" {
				attrName = p + ":" + a.Name.Local
			}
		}
		writeXMLAttr(out, attrName, a.Value)
	}
}

func writeXMLAttr(out *strings.Builder, name, val string) {
	out.WriteByte(' ')
	out.WriteString(name)
	out.WriteString(`="`)
	_ = xml.EscapeText(out, []byte(val))
	out.WriteByte('"')
}

func extractNotificationRule(items []simpleItem) string {
	for _, item := range items {
		name := strings.TrimSpace(item.Name)
		if strings.EqualFold(name, "Rule") || strings.EqualFold(name, "RuleName") {
			if val := strings.TrimSpace(item.Value); val != "" {
				return val
			}
		}
	}
	return ""
}

func classifyNotificationKind(itemName, topic string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(itemName)) {
	case "ismotion":
		return "motion", true
	case "ispeople", "isperson":
		return "person", true
	case "istpsmartevent":
		return "smart", true
	case "islinecross":
		return "line_cross", true
	case "isintrusion":
		return "intrusion", true
	case "istamper":
		return "tamper", true
	case "state", "logicalstate":
		return classifyTopicKind(topic), true
	default:
		return "", false
	}
}

func classifyTopicKind(topic string) string {
	lower := strings.ToLower(topic)
	switch {
	case strings.Contains(lower, "peopledetector"):
		return "person"
	case strings.Contains(lower, "tamperdetector"):
		return "tamper"
	case strings.Contains(lower, "linecrossdetector"):
		return "line_cross"
	case strings.Contains(lower, "intrusiondetector"):
		return "intrusion"
	case strings.Contains(lower, "tpsmarteventdetector"):
		return "smart"
	default:
		return "motion"
	}
}

func parseBoolValue(v string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "1", "yes":
		return true, true
	case "false", "0", "no":
		return false, true
	default:
		return false, false
	}
}
