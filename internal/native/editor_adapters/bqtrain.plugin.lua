-- Install as a local Studio plugin. No credentials or pairing data are saved.
local Http = game:GetService("HttpService")
local Changes = game:GetService("ChangeHistoryService")
local Encoding = game:GetService("EncodingService")
local capture
pcall(function() capture = game:GetService("StudioCaptureService") end)
local toolbar = plugin:CreateToolbar("BQTrain")
local open = toolbar:CreateButton("Pair", "Share active place with BQTrain", "", "BQTrain")
local info = DockWidgetPluginGuiInfo.new(Enum.InitialDockState.Float, false, false, 340, 160, 260, 140)
local widget = plugin:CreateDockWidgetPluginGuiAsync("BQTrainScene", info)
widget.Title = "BQTrain"
local function field(kind, top, caption)
    local control = Instance.new(kind)
    control.Size = UDim2.new(1, -20, 0, 34)
    control.Position = UDim2.fromOffset(10, top)
    control.Text = caption
    control.TextWrapped = true
    control.Parent = widget
    return control
end
local status = field("TextLabel", 10, "Pair to share the viewport and allow edits")
local code = field("TextBox", 52, "")
code.PlaceholderText = "Pairing code"
local toggle = field("TextButton", 94, "Pair scene")
local sequence = 0
local running = false

local function send(port, path, key, payload)
    local res = Http:RequestAsync({
        Url = "http://127.0.0.1:"..port..path,
        Method = "POST",
        Headers = {Authorization="Bearer "..key, ["Content-Type"]="application/json"},
        Body = Http:JSONEncode(payload)
    })
    if not res.Success then error("Disconnected") end
    return Http:JSONDecode(res.Body)
end

local function preview()
    if not capture or not capture:CanCaptureScreenshot() then return nil end
    local camera = workspace.CurrentCamera
    if not camera then return nil end
    local size = camera.ViewportSize
    if size.X <= 0 or size.Y <= 0 then return nil end
    local factor = math.min(1, 900 / math.max(size.X, size.Y))
    local item = capture:CaptureScreenshot({
        OutputSize=Vector2.new(math.floor(size.X*factor),math.floor(size.Y*factor)),
        Format=Enum.StudioCaptureScreenshotFormat.PNG,
        UICaptureMode=Enum.UICaptureMode.None,
    })
    local deadline = os.clock()+3
    while item.BufferStatus ~= Enum.StudioCaptureBufferStatus.Ready do
        if os.clock() > deadline or item.BufferStatus == Enum.StudioCaptureBufferStatus.Error then
            item:Destroy()
            return nil
        end
        task.wait(0.05)
    end
    local raw = item:GetBuffer()
    item:Destroy()
    if raw and buffer.len(raw) <= 2200000 then
        return buffer.tostring(Encoding:Base64Encode(raw))
    end
    return nil
end

local function vec(v) return Vector3.new(v[1], v[2], v[3]) end
local function tuple(v) return {v.X, v.Y, v.Z} end

local function gesture(a)
    local cam = workspace.CurrentCamera
    if a.kind == "orbit" then
        cam.CFrame = cam.CFrame * CFrame.Angles(-a.dy*3, -a.dx*3, 0)
    elseif a.kind == "pan" then
        cam.CFrame = cam.CFrame * CFrame.new(-a.dx*10, a.dy*10, 0)
    elseif a.kind == "zoom" then
        cam.CFrame = cam.CFrame * CFrame.new(0, 0, a.dy*8)
    elseif a.kind == "focus" then
        local item = game:GetService("Selection"):Get()[1]
        local pos = item and item:IsA("BasePart") and item.Position or Vector3.zero
        if (cam.CFrame.Position-pos).Magnitude > 0.1 then
            cam.CFrame = CFrame.lookAt(cam.CFrame.Position, pos)
        end
    end
    return {ok=true}
end

local function execute(method, args)
    if method == "gesture" then return gesture(args) end
    local objects, named = {}, {}
    for _, child in ipairs(workspace:GetChildren()) do
        if named[child.Name] ~= nil then named[child.Name] = false else named[child.Name] = child end
        if child:IsA("BasePart") and #objects < 240 then
            table.insert(objects,{name=child.Name,position=tuple(child.Position),
                scale=tuple(child.Size),rotation_degrees=tuple(child.Orientation)})
        end
    end
    if method == "get_scene" then return {objects=objects} end
    local add = method == "add_meshes"
    if not add and method ~= "update_meshes" then error("Invalid action") end
    local kinds = {cube=Enum.PartType.Block, sphere=Enum.PartType.Ball, cylinder=Enum.PartType.Cylinder}
    for _, row in ipairs(args.objects) do
        local old = named[row.name]
        if add then
            if old ~= nil or not kinds[row.kind] then error("Invalid primitive") end
        elseif not old or not old:IsA("Part") then
            error("Expected a unique part")
        end
    end
    local record = Changes:TryBeginRecording("BQTrain")
    if not record then error("Undo recording required") end
    local changed = {}
    local ok = pcall(function()
        for _, row in ipairs(args.objects) do
            local item = named[row.name]
            if add then
                item = Instance.new("Part")
                item.Name = row.name
                item.Anchored = true
                item.Shape = kinds[row.kind]
            end
            if row.position then item.Position = vec(row.position) end
            if row.scale then item.Size = vec(row.scale) end
            if row.rotation_degrees then item.Orientation = vec(row.rotation_degrees) end
            if row.color then item.Color = Color3.fromHex(row.color) end
            if add then item.Parent = workspace end
            table.insert(changed,item.Name)
        end
    end)
    Changes:FinishRecording(record,ok and Enum.FinishRecordingOperation.Commit or Enum.FinishRecordingOperation.Cancel)
    if not ok then error("Scene operation failed") end
    return {changed=changed}
end

local function disconnect()
    sequence = sequence+1
    running = false
    toggle.Text = "Pair scene"
    status.Text = "Disconnected"
    code.Text = ""
end
local function serve(number, port, key)
    local grant = send(port, "/pair", key, {editor="roblox"})
    local ok, allowed = pcall(function() return capture and capture:RequestScreenshotPermissionAsync() end)
    if number ~= sequence then return end
    status.Text = ok and allowed and "Sharing active scene" or "Connected without screenshots"
    local reply
    while running and number == sequence and widget.Enabled do
        local frame
        if ok and allowed then
            local success, value = pcall(preview)
            if success then frame = value end
        end
        if number ~= sequence then return end
        local data = send(port,"/tick",grant.token,{scene=game.Name,reply=reply,frame=frame})
        if number ~= sequence then return end
        reply = nil
        if data.command then
            local command = data.command
            local success, result = pcall(execute,command.method,command.arguments)
            reply = {id=command.id}
            if success then reply.result = result else reply.error = "scene" end
        end
        task.wait(reply and 0.05 or 0.5)
    end
end
toggle.Activated:Connect(function()
    if running then disconnect() return end
    local port, key = code.Text:match("^(%d+)%-([a-f0-9]+)$")
    code.Text = ""
    if not port or not key or #port > 5 or #key ~= 48 then status.Text = "Check pairing code" return end
    running = true
    sequence = sequence+1
    local number = sequence
    status.Text = "Connecting"
    toggle.Text = "Disconnect"
    task.spawn(function()
        pcall(serve,number,port,key)
        if number == sequence then disconnect() end
    end)
end)
open.Click:Connect(function() widget.Enabled = not widget.Enabled end)
widget:GetPropertyChangedSignal("Enabled"):Connect(function() if not widget.Enabled then disconnect() end end)
plugin.Unloading:Connect(disconnect)
