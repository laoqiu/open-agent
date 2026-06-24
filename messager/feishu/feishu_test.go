package feishu

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkcardkit "github.com/larksuite/oapi-sdk-go/v3/service/cardkit/v1"
)

func Test_updateCard(t *testing.T) {
	client := lark.NewClient("cli_aaa3ad80737adcd6", "OWE1pZJGEHHI6gTjXMlGnbXODUPqLz6Y")
	actionsJSON := "[{\"action\":\"partial_update_element\",\"params\":{\"element_id\":\"btn_confirm\",\"partial_element\":{\"disabled\":true,\"text\":{\"content\":\"已过期\"}}}},{\"action\":\"partial_update_element\",\"params\":{\"element_id\":\"btn_cancel\",\"partial_element\":{\"disabled\":true,\"text\":{\"content\":\"已过期\"}}}}]"
	cardID := `7654531064988568524`
	seq := int(2)
	req := larkcardkit.NewBatchUpdateCardReqBuilder().
		CardId(cardID).
		Body(larkcardkit.NewBatchUpdateCardReqBodyBuilder().
			Uuid(uuid.New().String()).
			Sequence(seq).
			Actions(actionsJSON).
			Build()).
		Build()
	resp, err := client.Cardkit.V1.Card.BatchUpdate(context.Background(), req)
	if err != nil {
		t.Error("card.disable.batch_update_error", "cardID", cardID, "err", err)
		return
	}
	fmt.Println(resp.RequestId())
	fmt.Println(resp.Code)
	fmt.Println(resp.Error())
}
