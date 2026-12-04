package desktop

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Materials are files a person uploads to a bot for a task (pictures, video,
// documents). They land under MaterialsRoot/<bot folder>/ in the owner's
// desktop container, where Thunar and the bot's Chromium file picker see
// them. The folder is a tidy convention, not a security boundary: every bot
// of one person shares that person's container and Linux user.
const (
	MaterialsRoot = ContainerHome + "/素材"
	// UploadMax is the largest single material file other desktop transfer
	// paths (bot-to-bot delegates, remote task attachments) accept. A team
	// may raise the person-to-bot material limit above it, up to UploadHardMax.
	UploadMax = 200 << 20
	// UploadHardMax is the protocol ceiling of one desktop upload. The team's
	// material limit is clamped to [UploadMinMB, UploadDefaultMB]; a person may
	// confirm sending a file over that limit, and the transport layers
	// (desktoppool, desktopd) then accept up to this ceiling.
	UploadHardMax = 2 << 30
	// UploadMinMB and UploadDefaultMB bound the team-wide material upload
	// setting. A team with no stored value gets UploadDefaultMB (1 GB); a
	// confirmed oversize send may go up to UploadHardMax.
	UploadMinMB     = UploadMax >> 20
	UploadDefaultMB = 1 << 10
	// UploadChunkMax is the largest decoded chunk one upload call carries.
	UploadChunkMax  = 4 << 20
	materialNameMax = 120
)

// UploadBudget is how long one material put may take: ten minutes of slack
// plus one second per megabyte (a 1 MB/s floor), capped at an hour. It is
// shared by the GUI's last chunk, the Hub's desktop put, and desktopd's HTTP
// deadlines so a multi-GB upload is never cut by a fixed ten-minute window.
func UploadBudget(size int64) time.Duration {
	budget := 10*time.Minute + time.Duration(size>>20)*time.Second
	if budget > time.Hour {
		budget = time.Hour
	}
	return budget
}

// ClampUploadMB keeps a stored or requested team limit inside the supported
// range. A zero or negative value is the default.
func ClampUploadMB(mb int64) int64 {
	if mb <= 0 {
		return UploadDefaultMB
	}
	if mb < UploadMinMB {
		return UploadMinMB
	}
	if mb > UploadDefaultMB {
		return UploadDefaultMB
	}
	return mb
}

// SafeMaterialName turns a display name into one path element: no
// separators, control characters, colons or leading dots, at most 120 runes.
// It returns "" when nothing usable is left.
func SafeMaterialName(name string) string {
	name = strings.TrimSpace(name)
	var b strings.Builder
	for _, r := range name {
		switch {
		case r == '/' || r == '\\' || r == ':' || r == 0 || unicode.IsControl(r):
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(strings.TrimSpace(b.String()), ".")
	out = strings.TrimSpace(out)
	if utf8.RuneCountInString(out) > materialNameMax {
		ext := path.Ext(out)
		if utf8.RuneCountInString(ext) > 16 {
			ext = ""
		}
		runes := []rune(strings.TrimSuffix(out, ext))
		out = string(runes[:materialNameMax-utf8.RuneCountInString(ext)]) + ext
	}
	if out == "" || out == "." || out == ".." || strings.Trim(out, "_ ") == "" {
		return ""
	}
	return out
}

// MaterialPeer is another bot of the same owner. The folder is resolved from
// both the id and the name, so a bot whose name sanitizes away still occupies
// its id folder.
type MaterialPeer struct {
	ID   string
	Name string
}

// MaterialsFolder picks one bot's directory under ~/素材. A usable name that
// no other bot wants is kept. A shared name, or a name that is another bot's
// id folder, falls back to this bot's id. If that id is taken too, a stable
// suffix is added. Two bots with the same display name both get their ids.
func MaterialsFolder(botID, botName string, others []MaterialPeer) string {
	all := make([]MaterialPeer, 0, 1+len(others))
	all = append(all, MaterialPeer{ID: botID, Name: botName})
	all = append(all, others...)
	preferred := make(map[string]string, len(all))
	counts := map[string]int{}
	for _, peer := range all {
		folder := preferredMaterialFolder(peer.ID, peer.Name)
		preferred[peer.ID] = folder
		counts[strings.ToLower(folder)]++
	}
	taken := map[string]struct{}{}
	assigned := map[string]string{}
	for _, peer := range all {
		folder := preferred[peer.ID]
		if counts[strings.ToLower(folder)] != 1 {
			continue
		}
		assigned[peer.ID] = folder
		taken[strings.ToLower(folder)] = struct{}{}
	}
	rest := make([]MaterialPeer, 0, len(all))
	for _, peer := range all {
		if _, ok := assigned[peer.ID]; !ok {
			rest = append(rest, peer)
		}
	}
	sort.Slice(rest, func(i, j int) bool { return rest[i].ID < rest[j].ID })
	for _, peer := range rest {
		folder := safeMaterialID(peer.ID)
		if _, ok := taken[strings.ToLower(folder)]; ok {
			folder = suffixedMaterialFolder(folder, peer.ID, taken)
		}
		assigned[peer.ID] = folder
		taken[strings.ToLower(folder)] = struct{}{}
	}
	if folder := assigned[botID]; folder != "" {
		return folder
	}
	return safeMaterialID(botID)
}

func preferredMaterialFolder(botID, botName string) string {
	id := safeMaterialID(botID)
	name := SafeMaterialName(botName)
	if name == "" || strings.EqualFold(name, id) {
		return id
	}
	return name
}

func safeMaterialID(botID string) string {
	if id := SafeMaterialName(botID); id != "" {
		return id
	}
	return "bot"
}

func suffixedMaterialFolder(base, raw string, taken map[string]struct{}) string {
	extra := SafeMaterialName(raw)
	if extra == "" || strings.EqualFold(extra, base) {
		extra = "2"
	}
	candidate := fitMaterialName(base+"-"+extra, "")
	if candidate != "" && !materialFolderTaken(candidate, taken) {
		return candidate
	}
	for n := 2; n < 100; n++ {
		candidate = fitMaterialName(fmt.Sprintf("%s-%d", base, n), "")
		if candidate != "" && !materialFolderTaken(candidate, taken) {
			return candidate
		}
	}
	return fitMaterialName(base+"-x", "")
}

func materialFolderTaken(folder string, taken map[string]struct{}) bool {
	_, ok := taken[strings.ToLower(folder)]
	return ok
}

// MaterialStoredName keeps a sanitized display name from colliding with
// another file in the same folder. The upload id is unique per attachment,
// so two screenshots that both arrive as image.png stay two files.
func MaterialStoredName(name, uploadID string) string {
	name = SafeMaterialName(name)
	uploadID = SafeMaterialName(uploadID)
	if name == "" || uploadID == "" {
		return ""
	}
	ext := path.Ext(name)
	if utf8.RuneCountInString(ext) > 16 {
		ext = ""
	}
	suffix := "-" + uploadID
	room := materialNameMax - utf8.RuneCountInString(ext) - utf8.RuneCountInString(suffix)
	if room < 1 {
		return fitMaterialName(uploadID, ext)
	}
	stem := []rune(strings.TrimSuffix(name, ext))
	if len(stem) > room {
		stem = stem[:room]
	}
	return SafeMaterialName(string(stem) + suffix + ext)
}

func fitMaterialName(stem, ext string) string {
	room := materialNameMax - utf8.RuneCountInString(ext)
	if room < 1 {
		return SafeMaterialName(ext)
	}
	runes := []rune(stem)
	if len(runes) > room {
		runes = runes[:room]
	}
	return SafeMaterialName(string(runes) + ext)
}

// MaterialPath is the container path of one uploaded file.
func MaterialPath(folder, fileName string) (string, error) {
	folder = SafeMaterialName(folder)
	fileName = SafeMaterialName(fileName)
	if folder == "" || fileName == "" {
		return "", fmt.Errorf("%w: file name is invalid", ErrInvalid)
	}
	return ContainerPath(MaterialsRoot + "/" + folder + "/" + fileName)
}

// MaterialDisplayPath is the ~/ form the person and the model are shown.
func MaterialDisplayPath(containerPath string) string {
	if strings.HasPrefix(containerPath, ContainerHome+"/") {
		return "~/" + strings.TrimPrefix(containerPath, ContainerHome+"/")
	}
	return containerPath
}

// AttachmentsStagingDir is where a remote-control attachment waits inside the
// bot container before it is moved next to its task. Hidden on purpose: it is
// not a folder the person or the bot browses.
const AttachmentsStagingDir = ContainerHome + "/.maclaw-attach"

// RenderAttachmentPlace returns the container command that moves a staged
// attachment to the task attachments folder. The file API wrote base64, so
// the command decodes it in place; both paths must stay under the container
// home. A control character in either path is refused here.
//
// It renders only; the caller runs the argv through the container command
// channel (a plain argv, no host shell).
func RenderAttachmentPlace(staging, target string) ([]string, error) {
	staging = strings.TrimSpace(staging)
	target = strings.TrimSpace(target)
	if staging == "" || target == "" {
		return nil, fmt.Errorf("attachment path is required")
	}
	for _, p := range []string{staging, target} {
		for _, r := range p {
			if r < 0x20 || r == 0x7f {
				return nil, fmt.Errorf("attachment path is invalid")
			}
		}
		resolved, err := ContainerPath(p)
		if err != nil {
			return nil, err
		}
		if !strings.HasPrefix(resolved+"/", ContainerHome+"/") {
			return nil, fmt.Errorf("attachment path is outside the desktop home")
		}
	}
	script := "set -e; mkdir -p -- $(dirname $2); "
	script += "base64 -d < $1 > $2.part; mv -f -- $2.part $2; rm -f -- $1"
	return []string{"sh", "-c", script, "sh", staging, target}, nil
}
