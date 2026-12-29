package daemon

import (
	"encoding/json"
	"testing"

	"github.com/orzlee/displayKvm/internal/model"
)

func TestAdmitRequestLockedDuringDraining_UpdateActions(t *testing.T) {
	d := &Daemon{draining: true}

	getReq := model.Request{
		Operation:  model.OperationManagement,
		Management: &model.ManagementRequest{Action: model.ManagementUpdateGet},
	}
	tracked, rejected := d.admitRequestLocked(getReq)
	if tracked || rejected {
		t.Fatalf("排空期应放行只读 update_get (tracked=false, rejected=false)，实际 tracked=%v rejected=%v", tracked, rejected)
	}

	trigData, _ := json.Marshal(model.ManagementUpdateTriggerRequest{Mode: model.UpdateTriggerModeCheckOnly})
	trigReq := model.Request{
		Operation:  model.OperationManagement,
		Management: &model.ManagementRequest{Action: model.ManagementUpdateTrigger, Data: trigData},
	}
	tracked, rejected = d.admitRequestLocked(trigReq)
	if tracked || !rejected {
		t.Fatalf("排空期应拒绝写型 update_trigger (tracked=false, rejected=true)，实际 tracked=%v rejected=%v", tracked, rejected)
	}
}
