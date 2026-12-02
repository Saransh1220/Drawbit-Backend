package infrastructure

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/drawbit/backend/internal/modules/billing/domain"
	"github.com/drawbit/backend/internal/shared/config"
)

type DodoClient struct {
	baseURL string
	apiKey  string
	client  *http.Client
}

func NewDodoClient(billing config.BillingConfig) *DodoClient {
	baseURL := "https://test.dodopayments.com"
	if billing.Environment == config.BillingLiveMode {
		baseURL = "https://live.dodopayments.com"
	}
	return &DodoClient{
		baseURL: baseURL, apiKey: billing.APIKey,
		client: &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

type product struct {
	ID       string `json:"product_id"`
	Quantity int    `json:"quantity"`
}

type customer struct {
	ID    string `json:"customer_id,omitempty"`
	Email string `json:"email,omitempty"`
	Name  string `json:"name,omitempty"`
}

func (d *DodoClient) CreateCheckout(ctx context.Context, checkout domain.Checkout) (domain.CheckoutSession, error) {
	body := struct {
		Products  []product         `json:"product_cart"`
		Customer  customer          `json:"customer"`
		ReturnURL string            `json:"return_url"`
		CancelURL string            `json:"cancel_url"`
		Metadata  map[string]string `json:"metadata"`
		Flags     struct {
			RedirectImmediately       bool `json:"redirect_immediately"`
			AllowCustomerEditingEmail bool `json:"allow_customer_editing_email"`
		} `json:"feature_flags"`
	}{
		Products:  []product{{ID: checkout.ProductID, Quantity: 1}},
		Customer:  customer{ID: checkout.CustomerID},
		ReturnURL: checkout.ReturnURL,
		CancelURL: checkout.CancelURL,
		Metadata:  map[string]string{"drawbit_user_id": checkout.UserID, "plan": "plus"},
	}
	body.Flags.RedirectImmediately = true
	if checkout.CustomerID == "" {
		body.Customer = customer{Email: checkout.Email, Name: checkout.Name}
	}
	var result struct {
		ID  string `json:"session_id"`
		URL string `json:"checkout_url"`
	}
	if err := d.request(ctx, http.MethodPost, "/checkouts", body, &result); err != nil {
		return domain.CheckoutSession{}, err
	}
	if !domain.ValidProviderID(result.ID, 128) || !isHostedHTTPSURL(result.URL) {
		return domain.CheckoutSession{}, fmt.Errorf("Dodo returned an incomplete checkout session")
	}
	return domain.CheckoutSession{ID: result.ID, URL: result.URL}, nil
}

func (d *DodoClient) CreatePortal(ctx context.Context, customerID, returnURL string) (string, error) {
	query := url.Values{"send_email": {"false"}, "return_url": {returnURL}}
	endpoint := "/customers/" + url.PathEscape(customerID) + "/customer-portal/session?" + query.Encode()
	var result struct {
		Link string `json:"link"`
	}
	if err := d.request(ctx, http.MethodPost, endpoint, nil, &result); err != nil {
		return "", err
	}
	if !isHostedHTTPSURL(result.Link) {
		return "", fmt.Errorf("Dodo returned an invalid portal link")
	}
	return result.Link, nil
}

func (d *DodoClient) request(ctx context.Context, method, path string, body, result any) error {
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, d.baseURL+path, payload)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+d.apiKey)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("Dodo returned HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(result)
}

func isHostedHTTPSURL(value string) bool {
	link, err := url.Parse(value)
	return err == nil && link.Scheme == "https" && link.Hostname() != "" && link.User == nil &&
		!strings.ContainsRune(value, '\\')
}
