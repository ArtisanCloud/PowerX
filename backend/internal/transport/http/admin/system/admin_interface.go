package system

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"

	"github.com/ArtisanCloud/PowerX/config"
	dto "github.com/ArtisanCloud/PowerX/pkg/dto"
	"github.com/gin-gonic/gin"
	"gorm.io/datatypes"
)

const standardAdminInterface = "standard"
const adminInterfaceSetting = "platform.admin_interface"

func installedAdminProfile() string {
	return strings.TrimSpace(os.Getenv("POWERX_ADMIN_PROFILE_ID"))
}

func validAdminInterface(id string) bool {
	return id == "" || id == standardAdminInterface || id == installedAdminProfile()
}

func (h *SetupHandler) adminInterface(c *gin.Context) string {
	id := standardAdminInterface
	if cfg := config.GetGlobalConfig(); cfg != nil && cfg.Install.AdminInterface != "" {
		id = cfg.Install.AdminInterface
	}
	if h.s != nil {
		if setting, err := h.s.GetSystem(c.Request.Context(), adminInterfaceSetting); err == nil && setting != nil {
			var selected string
			if json.Unmarshal(setting.ValueJSON, &selected) == nil && selected != "" {
				id = selected
			}
		}
	}
	return id
}

// Both handlers are mounted on the authenticated Root-only system group.
func (h *SetupHandler) GetAdminInterface(c *gin.Context) {
	dto.ResponseSuccess(c, gin.H{"selected": h.adminInterface(c), "available_profile": installedAdminProfile()})
}

func (h *SetupHandler) SetAdminInterface(c *gin.Context) {
	var input struct {
		Selected string `json:"selected"`
	}
	if err := c.ShouldBindJSON(&input); err != nil || input.Selected == "" || !validAdminInterface(input.Selected) {
		dto.ResponseError(c, http.StatusBadRequest, "Unknown admin interface", nil)
		return
	}
	data, _ := json.Marshal(input.Selected)
	group := "admin"
	if err := h.s.UpsertSystem(c.Request.Context(), adminInterfaceSetting, datatypes.JSON(data), &group, nil, nil); err != nil {
		dto.ResponseError(c, http.StatusInternalServerError, "Unable to save admin interface", err)
		return
	}
	h.GetAdminInterface(c)
}
