--[[--
Desk Buddy launcher for KOReader (part of the modified Desk Buddy, ink-painel-pc).

Opens Desk Buddy (/mnt/us/desk/run.sh --koreader) on top of KOReader and waits for it.
KOReader grabs the touchscreen for itself, so the grab is released while Desk Buddy runs
and taken back afterwards; then the whole screen is redrawn. run.sh leaves the Kindle UI
exactly as KOReader had it, so you land back where you were.

Use it from Tools › More tools › Desk Buddy, or bind "Abrir Desk Buddy" to a gesture
(Settings › Taps and gestures › Gesture manager).
--]]

local Device = require("device")
local Dispatcher = require("dispatcher")
local InfoMessage = require("ui/widget/infomessage")
local UIManager = require("ui/uimanager")
local WidgetContainer = require("ui/widget/container/widgetcontainer")
local ffi = require("ffi")
local logger = require("logger")
local _ = require("gettext")

local RUN_SH = "/mnt/us/desk/run.sh"
local EVIOCGRAB = 0x40044590 -- _IOW('E', 0x90, int)

pcall(require, "ffi/posix_h")
pcall(ffi.cdef, "int ioctl(int, unsigned long, ...);")

local DeskBuddy = WidgetContainer:extend{
    name = "deskbuddy",
    is_doc_only = false,
}

function DeskBuddy:onDispatcherRegisterActions()
    Dispatcher:registerAction("deskbuddy_open", {
        category = "none",
        event = "OpenDeskBuddy",
        title = _("Abrir Desk Buddy"),
        general = true,
    })
end

function DeskBuddy:init()
    self:onDispatcherRegisterActions()
    self.ui.menu:registerToMainMenu(self)
end

function DeskBuddy:addToMainMenu(menu_items)
    menu_items.deskbuddy = {
        text = _("Desk Buddy"),
        sorting_hint = "tools",
        callback = function()
            self:onOpenDeskBuddy()
        end,
    }
end

-- Take (1) or release (0) every input device KOReader has open.
local function setGrab(on)
    local input = Device.input
    if not input or not input.opened_devices then return end
    for path, fd in pairs(input.opened_devices) do
        if type(fd) == "number" and path ~= "fake_events" then
            local ok, err = pcall(ffi.C.ioctl, fd, EVIOCGRAB, ffi.cast("int", on))
            if not ok then
                logger.warn("deskbuddy: grab", on, path, err)
            end
        end
    end
end

local function fileExists(path)
    local f = io.open(path, "r")
    if f then f:close() return true end
    return false
end

function DeskBuddy:onOpenDeskBuddy()
    if not Device:isKindle() then
        UIManager:show(InfoMessage:new{ text = _("O Desk Buddy só roda no Kindle.") })
        return true
    end
    if not fileExists(RUN_SH) then
        UIManager:show(InfoMessage:new{ text = _("Desk Buddy não encontrado em /mnt/us/desk.") })
        return true
    end
    local msg = InfoMessage:new{ text = _("Abrindo o Desk Buddy…"), timeout = 1 }
    UIManager:show(msg)
    UIManager:forceRePaint()
    -- Let the message reach the screen, then hand the screen and the touchscreen over.
    UIManager:scheduleIn(0.5, function()
        UIManager:close(msg)
        setGrab(0)
        logger.info("deskbuddy: starting", RUN_SH)
        local rc = os.execute("/bin/sh " .. RUN_SH .. " --koreader")
        logger.info("deskbuddy: back from Desk Buddy", rc)
        setGrab(1)
        -- Desk Buddy drew over everything: redraw the whole screen with a full refresh.
        UIManager:setDirty("all", "full")
        UIManager:forceRePaint()
    end)
    return true
end

return DeskBuddy
