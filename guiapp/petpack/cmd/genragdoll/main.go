// Generate the official Ragdoll cat-girl pet pack.
//
// Run from guiapp/petpack:
//
//	go run ./cmd/genragdoll
//	go run ./cmd/genragdoll -adornments-only
//
// -adornments-only writes the three growth props and leaves the body art,
// native stills, and frontend image untouched.
//
// Layers are drawn in code so each texture's joint sits on the geometric
// center, which is the pivot the skeleton renderer uses. DeepSeek Harness
// pets are not inputs: this pack is MaClaw YAML, rig JSON, and PNG only.
package main

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"

	"github.com/RapidAI/CodeClaw/guiapp/petpack"
)

func main() {
	adornmentsOnly := false
	for _, arg := range os.Args[1:] {
		if arg == "-adornments-only" {
			adornmentsOnly = true
		}
	}
	if _, err := os.Stat("bundled"); err != nil {
		panic("run from guiapp/petpack so bundled/ is the output root")
	}
	dir := filepath.Join("bundled", "ragdoll")
	if adornmentsOnly {
		writeAdornmentTextures(filepath.Join(dir, "rig"))
		return
	}
	for _, sub := range []string{"native", "rig", "character"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			panic(err)
		}
	}
	textures := drawTextures(filepath.Join(dir, "rig"))
	rig := buildRig()
	performer := buildPerformer()
	rigRaw, err := json.MarshalIndent(rig, "", "  ")
	if err != nil {
		panic(err)
	}
	performerRaw, err := json.MarshalIndent(performer, "", "  ")
	if err != nil {
		panic(err)
	}
	assets := &petpack.PetPackRigAssets{
		Definition: "rig/ragdoll.pet-rig.json",
		Textures:   textures,
	}
	if err := os.WriteFile(filepath.Join(dir, "rig", "ragdoll.pet-rig.json"), rigRaw, 0o644); err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "character", "ragdoll.performer.json"), performerRaw, 0o644); err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pet-pack.yaml"), []byte(manifestYAML), 0o644); err != nil {
		panic(err)
	}
	if _, err := petpack.ValidateCharacterDefinition(performerRaw, rigRaw, assets); err != nil {
		panic(err)
	}
	texBytes := map[string][]byte{}
	for _, rel := range textures {
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			panic(err)
		}
		texBytes[rel] = raw
	}
	if err := petpack.ValidateRigTextureData(assets, texBytes); err != nil {
		panic(err)
	}

	resolved := &petpack.ResolvedPack{
		Manifest:  &petpack.PetPackManifest{ID: "ragdoll"},
		Renderer:  petpack.RendererCharacter,
		AssetFS:   os.DirFS(dir),
		Rig:       assets,
		Character: &petpack.PetPackCharacterAssets{Definition: "character/ragdoll.performer.json"},
	}
	renderer, err := petpack.NewRigRenderer(resolved)
	if err != nil || renderer == nil {
		panic(fmt.Sprintf("renderer: %v", err))
	}
	stills := []struct {
		name  string
		clips []string
		at    int
	}{
		{"idle", []string{"idle_breathe_loop", "expr_calm", "gaze_center", "secondary_idle"}, 900},
		{"listening", []string{"listen_loop", "expr_curious", "gaze_left", "secondary_listen"}, 400},
		{"thinking", []string{"think_loop", "expr_focus", "gaze_up", "secondary_think"}, 500},
		{"speaking", []string{"speak_loop", "expr_speak", "gaze_center", "secondary_speak"}, 480},
		{"done", []string{"done_loop", "expr_pleased", "gaze_center", "secondary_done"}, 240},
		{"alert", []string{"alert_loop", "expr_concerned", "gaze_right", "secondary_alert"}, 200},
		{"quiet", []string{"quiet_loop", "expr_tired", "gaze_center", "secondary_quiet"}, 600},
	}
	var preview *image.NRGBA
	for _, still := range stills {
		frame := renderer.RenderClips(still.clips, still.at, 256)
		if frame == nil {
			panic("empty still " + still.name)
		}
		path := filepath.Join(dir, "native", still.name+".png")
		if err := writePNG(path, frame); err != nil {
			panic(err)
		}
		if still.name == "idle" {
			preview = frame
		}
		fmt.Println("wrote", path)
	}
	if err := writePNG(filepath.Join(dir, "preview.png"), preview); err != nil {
		panic(err)
	}
	front := filepath.Join("..", "frontend", "src", "assets", "images", "maclaw-ragdoll.png")
	if err := writePNG(front, preview); err != nil {
		panic(err)
	}
	qa := filepath.Join(os.TempDir(), "maclaw-ragdoll-qa")
	_ = os.MkdirAll(qa, 0o755)
	for _, sample := range []struct {
		name  string
		clips []string
		at    int
	}{
		{"jump", []string{"jump_loop", "expr_pleased", "gaze_center", "secondary_idle"}, 200},
		{"bend", []string{"bend_loop", "expr_calm", "gaze_center", "secondary_idle"}, 400},
		{"walk", []string{"walk_loop", "expr_calm", "gaze_center", "secondary_idle"}, 160},
		{"run", []string{"run_loop", "expr_pleased", "gaze_center", "secondary_idle"}, 120},
		{"sing", []string{"sing_loop", "expr_speak", "gaze_center", "secondary_speak"}, 480},
		{"wait", []string{"react_long_idle_rest", "expr_wait", "gaze_center"}, 500},
		{"sulk", []string{"react_long_idle_sulk", "expr_sulk", "gaze_center"}, 860},
		{"pout", []string{"react_long_idle_pout", "expr_pout", "gaze_center"}, 1040},
	} {
		frame := renderer.RenderClips(sample.clips, sample.at, 256)
		path := filepath.Join(qa, sample.name+".png")
		if err := writePNG(path, frame); err != nil {
			panic(err)
		}
		fmt.Println("qa", path)
	}
	renderer.SetVisibleAdornmentSlots([]string{"mouse_charm", "slipper_l", "slipper_r", "mouse_pet"})
	settled := renderer.RenderClips([]string{"idle_breathe_loop", "expr_calm", "gaze_center", "secondary_idle"}, 1200, 256)
	if err := writePNG(filepath.Join(qa, "settled.png"), settled); err != nil {
		panic(err)
	}
	renderer.SetVisibleAdornmentSlots(nil)
	idleTop := opaqueTop(preview)
	jumpTop := opaqueTop(renderer.RenderClips([]string{"jump_loop"}, 200, 256))
	if jumpTop >= idleTop-12 {
		panic(fmt.Sprintf("jump does not clear the idle pose: jumpTop=%d idleTop=%d", jumpTop, idleTop))
	}
	idleX := centroidX(renderer.RenderClips([]string{"idle_breathe_loop"}, 0, 256))
	bendX := centroidX(renderer.RenderClips([]string{"bend_loop"}, 400, 256))
	if bendX < idleX+6 {
		panic(fmt.Sprintf("bend does not shift right: bend=%0.1f idle=%0.1f", bendX, idleX))
	}
	fmt.Println("ragdoll pack ok", dir)
}

const manifestYAML = `schema_version: 3
id: ragdoll
name: Ragdoll
version: 3.0.0
author: MaClaw Official
license: proprietary
description: "A ragdoll cat-girl who walks the desktop, grows while she stays with you, and gains a charm, slippers, and a little mouse"
tier: figurative
min_maclaw_version: "0.0.0"
label:
  en: Ragdoll
  zh-Hans: 布偶猫
  zh-Hant: 布偶貓
description_i18n:
  en: "A ragdoll cat-girl who walks the desktop and grows as she stays with you: a mouse charm, then slippers, then a small mouse beside her. She signals when work starts, needs you, finishes, or fails"
  zh-Hans: "会在桌面上走动、奔跑、跳跃、弯腰和唱歌的布偶猫女娘。陪伴越久会稍稍长大，先在手上挂一只小老鼠，再穿上拖鞋，后来身旁多一只小老鼠，并在任务开始、需要你、完成或失败时提醒你"
  zh-Hant: "會在桌面上走動、奔跑、跳躍、彎腰和唱歌的布偶貓女娘。陪伴越久會稍稍長大，先在手上掛一隻小老鼠，再穿上拖鞋，後來身旁多一隻小老鼠，並在任務開始、需要你、完成或失敗時提醒你"
preview: preview.png
default_size: 224
tone: balanced
tags: ["official", "default"]
renderer: native-character
face_overlay: false
assets:
  preview: preview.png
  native:
    idle: native/idle.png
    listening: native/listening.png
    thinking: native/thinking.png
    speaking: native/speaking.png
    done: native/done.png
    alert: native/alert.png
    quiet: native/quiet.png
  rig:
    definition: rig/ragdoll.pet-rig.json
    textures:
      - rig/tail.png
      - rig/leg-l.png
      - rig/leg-r.png
      - rig/torso.png
      - rig/arm-l.png
      - rig/arm-r.png
      - rig/head.png
      - rig/ear-l.png
      - rig/ear-r.png
      - rig/braid.png
      - rig/braid-tip.png
      - rig/brow.png
      - rig/blush.png
      - rig/mouth.png
      - rig/mouth-open.png
      - rig/mouth-cat.png
      - rig/eyes.png
      - rig/eyes-happy.png
      - rig/eyes-star.png
      - rig/eyes-sleepy.png
      - rig/fx-empty.png
      - rig/fx-heart.png
      - rig/fx-sparkle.png
      - rig/fx-note.png
      - rig/fx-zzz.png
      - rig/fx-question.png
      - rig/fx-sweat.png
      - rig/mouse-charm.png
      - rig/slipper.png
      - rig/mouse-pet.png
  character:
    definition: character/ragdoll.performer.json
fallback:
  renderer: native-skeleton
  idle: native/idle.png
variants:
  - id: default
    tier: figurative
    renderer: native-character
    face_overlay: false
    assets:
      native:
        idle: native/idle.png
        listening: native/listening.png
        thinking: native/thinking.png
        speaking: native/speaking.png
        done: native/done.png
        alert: native/alert.png
        quiet: native/quiet.png
      rig:
        definition: rig/ragdoll.pet-rig.json
        textures:
          - rig/tail.png
          - rig/leg-l.png
          - rig/leg-r.png
          - rig/torso.png
          - rig/arm-l.png
          - rig/arm-r.png
          - rig/head.png
          - rig/ear-l.png
          - rig/ear-r.png
          - rig/braid.png
          - rig/braid-tip.png
          - rig/brow.png
          - rig/blush.png
          - rig/mouth.png
          - rig/mouth-open.png
          - rig/mouth-cat.png
          - rig/eyes.png
          - rig/eyes-happy.png
          - rig/eyes-star.png
          - rig/eyes-sleepy.png
          - rig/fx-empty.png
          - rig/fx-heart.png
          - rig/fx-sparkle.png
          - rig/fx-note.png
          - rig/fx-zzz.png
          - rig/fx-question.png
          - rig/fx-sweat.png
          - rig/mouse-charm.png
          - rig/slipper.png
          - rig/mouse-pet.png
      character:
        definition: character/ragdoll.performer.json
  - id: classic
    tier: classic
    renderer: procedural-fallback
    face_overlay: true
motion:
  idle_ms: 4000
  listening_ms: 1200
  thinking_ms: 1800
  speaking_ms: 1280
  amplitude: 1
  sound_profile: classic
  pitch: 1
capabilities:
  supports_done_state: true
  supports_alert_state: true
  pet_performance_v3: true
  supports_task_duty: true
adornments:
  - id: mouse-charm
    slots: [mouse_charm]
  - id: slippers
    slots: [slipper_l, slipper_r]
  - id: mouse-pet
    slots: [mouse_pet]
rearing:
  stages:
    - id: familiar
      after_ms: 7200000
      scale: 1.04
      cue: notice
      adornments: [mouse-charm]
    - id: grown
      after_ms: 86400000
      scale: 1.1
      cue: celebrate
      adornments: [mouse-charm, slippers]
    - id: settled
      after_ms: 259200000
      scale: 1.18
      cue: celebrate
      adornments: [mouse-charm, slippers, mouse-pet]
`

func buildRig() *petpack.Rig {
	clips := map[string]petpack.RigClip{}
	add := func(name string, clip petpack.RigClip) {
		clips[name] = clip
	}
	// Idle: breathe, look, blink, then the large actions.
	add("idle_breathe_in", clip(420, false, 0, "", false, tr().
		k("root", kf(0, 0, 2, 0, ""), kf(420, 0, 0, 0, "ease-in-out")).
		k("torso", kfs(0, 0.98, ""), kfs(420, 1.02, "ease-in-out"))))
	add("idle_breathe_loop", clip(3200, true, 80, "", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(800, 0, -4, 0, "ease-in-out"), kf(1800, 0, -1, 0, "ease-in-out"), kf(3200, 0, 0, 0, "ease-in-out")).
		k("torso", kfs(0, 1, ""), kfs(800, 1.04, "ease-in-out"), kfs(1800, 1.015, "ease-in-out"), kfs(3200, 1, "ease-in-out"))))
	add("idle_breathe_out", clip(360, false, 0, "", false, tr().
		k("root", kf(0, 0, -2, 0, ""), kf(360, 0, 0, 0, "ease-in-out")).
		k("torso", kfs(0, 1.02, ""), kfs(360, 1, "ease-in-out"))))

	add("idle_look_left_in", clip(420, false, 0, "", false, tr().
		k("head", kf(0, 0, 0, 4, ""), kf(120, 0, 0, 8, "ease-out"), kf(420, -2, 0, -18, "ease-in-out"))))
	add("idle_look_left_loop", clip(2600, true, 0, "", false, tr().
		k("head", kf(0, 0, 0, -18, ""), kf(900, -4, 0, -26, "ease-in-out"), kf(1800, -2, 0, -16, "ease-in-out"), kf(2600, 0, 0, -18, "ease-in-out"))))
	add("idle_look_left_out", clip(380, false, 0, "", false, tr().
		k("head", kf(0, -2, 0, -16, ""), kf(380, 0, 0, 0, "ease-in-out"))))

	add("idle_look_right_in", clip(420, false, 0, "", false, tr().
		k("head", kf(0, 0, 0, -4, ""), kf(120, 0, 0, -8, "ease-out"), kf(420, 2, 0, 18, "ease-in-out"))))
	add("idle_look_right_loop", clip(2600, true, 0, "", false, tr().
		k("head", kf(0, 0, 0, 18, ""), kf(900, 4, 0, 26, "ease-in-out"), kf(1800, 2, 0, 16, "ease-in-out"), kf(2600, 0, 0, 18, "ease-in-out"))))
	add("idle_look_right_out", clip(380, false, 0, "", false, tr().
		k("head", kf(0, 2, 0, 16, ""), kf(380, 0, 0, 0, "ease-in-out"))))

	add("idle_blink_in", clip(160, false, 0, "blink", false, tr().
		k("eyes", kfs(0, 1, ""), kfs(160, 0.16, "ease-out"))))
	add("idle_blink_loop", clip(1100, true, 0, "", false, tr().
		k("eyes", kfs(0, 0.16, ""), kfs(140, 1, "ease-out"), kfs(700, 1, ""), kfs(820, 0.2, "ease-out"), kfs(980, 1, "ease-out"), kfs(1100, 0.16, "ease-in-out"))))
	add("idle_blink_out", clip(180, false, 0, "", false, tr().
		k("eyes", kfs(0, 0.2, ""), kfs(180, 1, "ease-out"))))

	add("walk_in", clip(360, false, 0, "", false, tr().
		k("root", kf(0, 0, -2, 0, ""), kf(160, 0, 6, 0, "ease-out"), kf(360, 0, 0, 0, "ease-in-out")).
		k("leg_l", kf(0, 0, 0, 0, ""), kf(360, 0, -8, 8, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, 0, ""), kf(360, 0, 0, -18, "ease-in-out"))))
	add("walk_loop", clip(640, true, 110, "step", true, march(640, 26, 36, 8)))
	add("walk_out", clip(340, false, 0, "", false, tr().
		k("root", kf(0, 0, -4, 0, ""), kf(340, 0, 0, 0, "ease-in-out")).
		k("leg_l", kf(0, 0, -8, 6, ""), kf(340, 0, 0, 0, "ease-in-out")).
		k("leg_r", kf(0, 0, 2, -4, ""), kf(340, 0, 0, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 16, ""), kf(340, 0, 0, 0, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, -16, ""), kf(340, 0, 0, 0, "ease-in-out"))))

	add("run_in", clip(280, false, 0, "", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(120, 0, 8, 0, "ease-out"), kf(280, 0, -6, 0, "ease-in-out")).
		k("torso", kf(0, 0, 0, 0, ""), kf(280, 0, 0, -8, "ease-out"))))
	add("run_loop", clip(420, true, 200, "run", true, march(420, 40, 58, 16)))
	add("run_out", clip(300, false, 0, "land", false, tr().
		k("root", kf(0, 0, -10, 0, ""), kf(140, 0, 8, 0, "ease-out"), kf(300, 0, 0, 0, "ease-in-out")).
		k("leg_l", kf(0, 0, -12, 10, ""), kf(300, 0, 0, 0, "ease-in-out")).
		k("leg_r", kf(0, 0, 4, -8, ""), kf(300, 0, 0, 0, "ease-in-out"))))

	add("jump_in", clip(340, false, 0, "jump", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(140, 0, 12, 0, "ease-out"), kf(340, 0, -28, 0, "ease-out")).
		k("leg_l", kf(0, 0, 0, 0, ""), kf(140, 0, 4, 22, "ease-out"), kf(340, 0, -6, 18, "ease-in-out")).
		k("leg_r", kf(0, 0, 0, 0, ""), kf(140, 0, 4, -22, "ease-out"), kf(340, 0, -6, -18, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 0, ""), kf(340, 0, 0, 70, "ease-out")).
		k("arm_r", kf(0, 0, 0, 0, ""), kf(340, 0, 0, -70, "ease-out"))))
	add("jump_loop", clip(520, true, 0, "", false, tr().
		k("root", kf(0, 0, -56, 0, ""), kf(260, 0, -48, 0, "ease-in-out"), kf(520, 0, -56, 0, "ease-in-out")).
		k("leg_l", kf(0, 0, -8, 28, ""), kf(520, 0, -8, 28, "")).
		k("leg_r", kf(0, 0, -8, -28, ""), kf(520, 0, -8, -28, "")).
		k("arm_l", kf(0, 0, 0, 130, ""), kf(260, 0, -4, 146, "ease-in-out"), kf(520, 0, 0, 130, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, -130, ""), kf(260, 0, -4, -146, "ease-in-out"), kf(520, 0, 0, -130, "ease-in-out")).
		k("torso", kf(0, 0, 0, -6, ""), kf(520, 0, 0, -6, ""))))
	add("jump_out", clip(360, false, 0, "land", false, tr().
		k("root", kf(0, 0, -20, 0, ""), kf(160, 0, 10, 0, "ease-out"), kf(360, 0, 0, 0, "ease-in-out")).
		k("leg_l", kf(0, 0, -4, 16, ""), kf(160, 0, 6, 20, "ease-out"), kf(360, 0, 0, 0, "ease-in-out")).
		k("leg_r", kf(0, 0, -4, -16, ""), kf(160, 0, 6, -20, "ease-out"), kf(360, 0, 0, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 40, ""), kf(360, 0, 0, 0, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, -40, ""), kf(360, 0, 0, 0, "ease-in-out"))))

	add("bend_in", clip(560, false, 0, "bend", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(160, 0, -4, 0, "ease-out"), kf(560, 4, 10, 0, "ease-in-out")).
		k("torso", kf(0, 0, 0, -8, ""), kf(560, 0, 0, 62, "ease-in-out")).
		k("head", kf(0, 0, 0, 4, ""), kf(560, 0, 0, -40, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 0, ""), kf(560, 0, 6, 24, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, 0, ""), kf(560, 0, 6, 18, "ease-in-out"))))
	add("bend_loop", clip(1400, true, 0, "", false, tr().
		k("root", kf(0, 4, 10, 0, ""), kf(700, 6, 12, 0, "ease-in-out"), kf(1400, 4, 10, 0, "ease-in-out")).
		k("torso", kf(0, 0, 0, 62, ""), kf(700, 0, 0, 68, "ease-in-out"), kf(1400, 0, 0, 62, "ease-in-out")).
		k("head", kf(0, 0, 0, -40, ""), kf(700, 0, 0, -46, "ease-in-out"), kf(1400, 0, 0, -40, "ease-in-out")).
		k("arm_l", kf(0, 0, 6, 24, ""), kf(1400, 0, 6, 24, "")).
		k("arm_r", kf(0, 0, 6, 18, ""), kf(1400, 0, 6, 18, ""))))
	add("bend_out", clip(480, false, 0, "", false, tr().
		k("torso", kf(0, 0, 0, 62, ""), kf(480, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, 0, 0, -40, ""), kf(480, 0, 0, 0, "ease-in-out")).
		k("root", kf(0, 4, 10, 0, ""), kf(480, 0, 0, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, 4, 20, ""), kf(480, 0, 0, 0, "ease-in-out")).
		k("arm_r", kf(0, 0, 4, 14, ""), kf(480, 0, 0, 0, "ease-in-out"))))

	add("stretch_in", clip(520, false, 0, "stretch", false, tr().
		k("root", kf(0, 0, 2, 0, ""), kf(180, 0, 6, 0, "ease-out"), kf(520, 0, -14, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 10, ""), kf(520, 0, 0, 150, "ease-out")).
		k("arm_r", kf(0, 0, 0, -10, ""), kf(520, 0, 0, -150, "ease-out")).
		k("torso", kfs(0, 1, ""), kfs(520, 1.08, "ease-out"))))
	add("stretch_loop", clip(1600, true, 0, "", false, tr().
		k("root", kf(0, 0, -14, 0, ""), kf(600, 0, -20, 0, "ease-in-out"), kf(1600, 0, -14, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 150, ""), kf(700, 0, -4, 162, "ease-in-out"), kf(1600, 0, 0, 150, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, -150, ""), kf(800, 0, -4, -158, "ease-in-out"), kf(1600, 0, 0, -150, "ease-in-out"))))
	add("stretch_out", clip(440, false, 0, "", false, tr().
		k("root", kf(0, 0, -12, 0, ""), kf(440, 0, 0, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 140, ""), kf(440, 0, 0, 0, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, -140, ""), kf(440, 0, 0, 0, "ease-in-out")).
		k("torso", kfs(0, 1.06, ""), kfs(440, 1, "ease-in-out"))))

	add("sing_in", singIn())
	add("sing_loop", singLoop("sing"))
	add("sing_out", singOut())
	add("speak_in", singIn())
	add("speak_loop", singLoop("sing"))
	add("speak_out", singOut())

	add("rest_in", clip(520, false, 0, "rest", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(520, 0, 14, 0, "ease-in-out")).
		k("head", kf(0, 0, 0, 0, ""), kf(520, 0, 4, 10, "ease-in-out")).
		k("eyes", kfs(0, 1, ""), kfs(520, 0.55, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 0, ""), kf(520, 0, 4, 12, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, 0, ""), kf(520, 0, 4, -12, "ease-in-out"))))
	add("rest_loop", clip(3600, true, 0, "", false, tr().
		k("root", kf(0, 0, 14, 0, ""), kf(1600, 0, 16, 0, "ease-in-out"), kf(3600, 0, 14, 0, "ease-in-out")).
		k("eyes", kfs(0, 0.55, ""), kfs(1800, 0.42, "ease-in-out"), kfs(3600, 0.55, "ease-in-out"))))
	add("rest_out", clip(460, false, 0, "", false, tr().
		k("root", kf(0, 0, 14, 0, ""), kf(460, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, 0, 4, 10, ""), kf(460, 0, 0, 0, "ease-in-out")).
		k("eyes", kfs(0, 0.55, ""), kfs(460, 1, "ease-out"))))

	// Named idle floor that the large actions do not cover. Travel stays 0
	// so these poses do not walk her. None of them use the notice cue.
	add("idle_shift_in", clip(480, false, 0, "", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(160, -3, 1, 0, "ease-out"), kf(480, 7, 3, 0, "ease-in-out")).
		k("hip", kf(0, 0, 0, 0, ""), kf(160, 0, 2, -3, "ease-out"), kf(480, 2, 0, 6, "ease-in-out")).
		k("torso", kf(0, 0, 0, 0, ""), kf(150, 0, 0, -7, "ease-out"), kf(480, 0, 0, 12, "ease-in-out")).
		k("head", kf(0, 0, 0, 0, ""), kf(150, 0, 0, -2, ""), kf(320, 0, 0, 1, "ease-out"), kf(480, 0, 0, 8, "ease-in-out"))))
	add("idle_shift_loop", clip(2800, true, 0, "", false, tr().
		k("root", kf(0, 7, 3, 0, ""), kf(1400, 8, 4, 0, "ease-in-out"), kf(2800, 7, 3, 0, "ease-in-out")).
		k("hip", kf(0, 2, 0, 6, ""), kf(1400, 3, 1, 7, "ease-in-out"), kf(2800, 2, 0, 6, "ease-in-out")).
		k("torso", kf(0, 0, 0, 12, ""), kf(1000, 0, 0, 14, "ease-in-out"), kf(2000, 0, 0, 10, "ease-in-out"), kf(2800, 0, 0, 12, "ease-in-out")).
		k("head", kf(0, 0, 0, 8, ""), kf(1400, 0, 0, 11, "ease-in-out"), kf(2800, 0, 0, 8, "ease-in-out"))))
	add("idle_shift_out", clip(420, false, 0, "", false, tr().
		k("root", kf(0, 7, 3, 0, ""), kf(200, 2, 1, 0, "ease-in-out"), kf(420, 0, 0, 0, "ease-in-out")).
		k("hip", kf(0, 2, 0, 6, ""), kf(420, 0, 0, 0, "ease-in-out")).
		k("torso", kf(0, 0, 0, 12, ""), kf(180, 0, 0, 3, "ease-in-out"), kf(420, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, 0, 0, 8, ""), kf(180, 0, 0, 6, "ease-out"), kf(420, 0, 0, 0, "ease-in-out"))))

	add("idle_drift_in", clip(720, false, 0, "", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(140, 0, -3, 0, "ease-out"), kf(400, 0, 6, 0, "ease-in-out"), kf(720, 1, 8, 0, "ease-in-out")).
		k("torso", kf(0, 0, 0, 0, ""), kf(150, 0, 0, -2, "ease-out"), kf(420, 0, 0, 3, "ease-in-out"), kf(720, 0, 0, 4, "ease-in-out")).
		k("head", kf(0, 0, 0, 0, ""), kf(420, 0, 1, 0, "ease-out"), kf(720, -2, 3, -14, "ease-in-out")).
		k("eyes", kf(0, 0, 0, 0, ""), kf(480, 0, 0, 0, ""), kf(720, -3, 1, 0, "ease-in-out"))))
	add("idle_drift_loop", clip(3200, true, 0, "", false, tr().
		k("root", kf(0, 1, 8, 0, ""), kf(1600, 2, 10, 0, "ease-in-out"), kf(3200, 1, 8, 0, "ease-in-out")).
		k("torso", kf(0, 0, 0, 4, ""), kf(1600, 0, 0, 5, "ease-in-out"), kf(3200, 0, 0, 4, "ease-in-out")).
		k("head", kf(0, -2, 3, -14, ""), kf(1200, -4, 4, -18, "ease-in-out"), kf(2400, -1, 2, -12, "ease-in-out"), kf(3200, -2, 3, -14, "ease-in-out")).
		k("eyes", kf(0, -3, 1, 0, ""), kf(1400, -4, 1, 0, "ease-in-out"), kf(3200, -3, 1, 0, "ease-in-out"))))
	add("idle_drift_out", clip(480, false, 0, "", false, tr().
		k("root", kf(0, 1, 8, 0, ""), kf(200, 0, 2, 0, "ease-in-out"), kf(480, 0, 0, 0, "ease-in-out")).
		k("torso", kf(0, 0, 0, 4, ""), kf(200, 0, 0, 1, "ease-in-out"), kf(480, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, -2, 3, -14, ""), kf(200, -2, 2, -10, "ease-out"), kf(480, 0, 0, 0, "ease-in-out")).
		k("eyes", kf(0, -3, 1, 0, ""), kf(280, -2, 0, 0, "ease-in-out"), kf(480, 0, 0, 0, "ease-in-out"))))

	add("idle_groom_in", clip(640, false, 0, "", false, tr().
		k("torso", kf(0, 0, 0, 0, ""), kf(180, 0, 0, -3, "ease-out"), kf(640, 0, 0, -6, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 0, ""), kf(140, 0, 2, -8, "ease-out"), kf(640, 4, -16, 72, "ease-out")).
		k("head", kf(0, 0, 0, 0, ""), kf(220, 0, 0, 1, ""), kf(640, -2, -2, -16, "ease-in-out"))))
	add("idle_groom_loop", clip(2400, true, 0, "", false, tr().
		k("torso", kf(0, 0, 0, -6, ""), kf(900, 0, 0, -8, "ease-in-out"), kf(2400, 0, 0, -6, "ease-in-out")).
		k("arm_l", kf(0, 4, -16, 72, ""), kf(800, 6, -20, 84, "ease-in-out"), kf(1600, 2, -12, 64, "ease-in-out"), kf(2400, 4, -16, 72, "ease-in-out")).
		k("head", kf(0, -2, -2, -16, ""), kf(1100, -3, -3, -20, "ease-in-out"), kf(2400, -2, -2, -16, "ease-in-out"))))
	add("idle_groom_out", clip(520, false, 0, "", false, tr().
		k("torso", kf(0, 0, 0, -6, ""), kf(240, 0, 0, -2, "ease-in-out"), kf(520, 0, 0, 0, "ease-in-out")).
		k("arm_l", kf(0, 4, -16, 72, ""), kf(220, 2, -6, 30, "ease-in-out"), kf(520, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, -2, -2, -16, ""), kf(220, -2, -1, -12, "ease-out"), kf(520, 0, 0, 0, "ease-in-out"))))

	add("idle_attend_in", clip(500, false, 0, "", false, tr().
		k("root", kf(0, 0, 5, 0, ""), kf(160, 0, 6, 0, "ease-out"), kf(500, 0, -2, 0, "ease-out")).
		k("torso", kf(0, 0, 0, 5, ""), kf(140, 0, 0, 7, "ease-out"), kf(500, 0, 0, -2, "ease-in-out")).
		k("head", kf(0, 0, 2, 4, ""), kf(200, 0, 3, 5, "ease-out"), kf(500, 0, -2, -3, "ease-in-out")).
		k("eyes", sc(0, 1, 0.72, ""), sc(180, 1.02, 0.62, "ease-out"), sc(500, 1.08, 1.06, "ease-out"))))
	add("idle_attend_loop", clip(2200, true, 0, "", false, tr().
		k("root", kf(0, 0, -2, 0, ""), kf(1100, 0, -3, 0, "ease-in-out"), kf(2200, 0, -2, 0, "ease-in-out")).
		k("torso", kf(0, 0, 0, -2, ""), kf(800, 0, 0, -3, "ease-in-out"), kf(2200, 0, 0, -2, "ease-in-out")).
		k("head", kf(0, 0, -2, -3, ""), kf(1200, 1, -3, -4, "ease-in-out"), kf(2200, 0, -2, -3, "ease-in-out")).
		k("eyes", sc(0, 1.08, 1.06, ""), sc(1000, 1.12, 1.08, "ease-in-out"), sc(2200, 1.08, 1.06, "ease-in-out"))))
	add("idle_attend_out", clip(400, false, 0, "", false, tr().
		k("root", kf(0, 0, -2, 0, ""), kf(180, 0, 0, 0, "ease-in-out"), kf(400, 0, 0, 0, "")).
		k("torso", kf(0, 0, 0, -2, ""), kf(160, 0, 0, 0, "ease-in-out"), kf(400, 0, 0, 0, "")).
		k("head", kf(0, 0, -2, -3, ""), kf(160, 0, -1, -3, ""), kf(400, 0, 0, 0, "ease-in-out")).
		k("eyes", sc(0, 1.08, 1.06, ""), sc(220, 1.02, 1.02, "ease-in-out"), sc(400, 1, 1, "ease-in-out"))))

	add("idle_notice_in", clip(520, false, 0, "", false, tr().
		k("torso", kf(0, 0, 0, 0, ""), kf(140, 0, 0, -4, "ease-out"), kf(520, 0, 0, 11, "ease-in-out")).
		k("head", kf(0, 0, 0, 0, ""), kf(280, 0, 0, 2, "ease-out"), kf(520, 0, 0, 16, "ease-in-out")).
		k("eyes", kf(0, 0, 0, 0, ""), kf(360, 1, 0, 0, "ease-out"), kf(520, 3, 0, 0, "ease-in-out"))))
	add("idle_notice_loop", clip(2600, true, 0, "", false, tr().
		k("torso", kf(0, 0, 0, 11, ""), kf(900, 0, 0, 13, "ease-in-out"), kf(1800, 0, 0, 9, "ease-in-out"), kf(2600, 0, 0, 11, "ease-in-out")).
		k("head", kf(0, 0, 0, 16, ""), kf(1100, 0, 0, 18, "ease-in-out"), kf(2000, 0, 0, 14, "ease-in-out"), kf(2600, 0, 0, 16, "ease-in-out")).
		k("eyes", kf(0, 3, 0, 0, ""), kf(1200, 4, -1, 0, "ease-in-out"), kf(2600, 3, 0, 0, "ease-in-out"))))
	add("idle_notice_out", clip(440, false, 0, "", false, tr().
		k("torso", kf(0, 0, 0, 11, ""), kf(180, 0, 0, 2, "ease-in-out"), kf(440, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, 0, 0, 16, ""), kf(180, 0, 0, 12, "ease-out"), kf(440, 0, 0, 0, "ease-in-out")).
		k("eyes", kf(0, 3, 0, 0, ""), kf(240, 2, 0, 0, "ease-in-out"), kf(440, 0, 0, 0, "ease-in-out"))))

	add("listen_in", clip(400, false, 0, "", false, tr().
		k("head", kf(0, 0, 0, 2, ""), kf(400, -2, 0, -14, "ease-in-out")).
		k("torso", kf(0, 0, 0, 0, ""), kf(400, 0, 0, -6, "ease-in-out"))))
	add("listen_loop", clip(1500, true, 0, "", false, tr().
		k("head", kf(0, 0, 0, -14, ""), kf(700, -3, 0, -18, "ease-in-out"), kf(1500, 0, 0, -14, "ease-in-out"))))
	add("listen_out", clip(340, false, 0, "", false, tr().
		k("head", kf(0, -2, 0, -12, ""), kf(340, 0, 0, 0, "ease-in-out")).
		k("torso", kf(0, 0, 0, -4, ""), kf(340, 0, 0, 0, "ease-in-out"))))

	add("think_in", clip(420, false, 0, "", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(420, 0, 2, 0, "ease-in-out")).
		k("head", kf(0, 0, 0, 0, ""), kf(420, 2, -2, 8, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 0, ""), kf(420, 6, -10, 48, "ease-out"))))
	// Thinking stays on the chin-rest from think_in. Idle clips are what travel.
	add("think_loop", clip(1800, true, 0, "", false, tr().
		k("root", kf(0, 0, 2, 0, ""), kf(900, 0, 0, 0, "ease-in-out"), kf(1800, 0, 2, 0, "ease-in-out")).
		k("head", kf(0, 2, -2, 8, ""), kf(900, 1, -4, 6, "ease-in-out"), kf(1800, 2, -2, 8, "ease-in-out")).
		k("arm_l", kf(0, 6, -10, 48, ""), kf(900, 5, -12, 52, "ease-in-out"), kf(1800, 6, -10, 48, "ease-in-out"))))
	add("think_out", clip(360, false, 0, "", false, tr().
		k("head", kf(0, 2, -2, 8, ""), kf(360, 0, 0, 0, "ease-in-out")).
		k("arm_l", kf(0, 6, -10, 48, ""), kf(360, 0, 0, 0, "ease-in-out")).
		k("root", kf(0, 0, 2, 0, ""), kf(360, 0, 0, 0, "ease-in-out"))))

	add("done_in", clip(420, false, 0, "celebrate", false, tr().
		k("root", kf(0, 0, 4, 0, ""), kf(160, 0, 10, 0, "ease-out"), kf(420, 0, -36, 0, "ease-out")).
		k("arm_l", kf(0, 0, 0, 0, ""), kf(420, 0, 0, 140, "ease-out")).
		k("arm_r", kf(0, 0, 0, 0, ""), kf(420, 0, 0, -140, "ease-out"))))
	add("done_loop", clip(900, true, 0, "", false, tr().
		k("root", kf(0, 0, -28, 0, ""), kf(360, 0, -16, 0, "ease-in-out"), kf(900, 0, -28, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 130, ""), kf(900, 0, 0, 120, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, -130, ""), kf(900, 0, 0, -120, "ease-in-out"))))
	add("done_out", clip(400, false, 0, "land", false, tr().
		k("root", kf(0, 0, -12, 0, ""), kf(160, 0, 8, 0, "ease-out"), kf(400, 0, 0, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 80, ""), kf(400, 0, 0, 0, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, -80, ""), kf(400, 0, 0, 0, "ease-in-out"))))

	add("alert_in", clip(280, false, 0, "alert", false, tr().
		k("root", kf(0, 0, 2, 0, ""), kf(100, 0, 6, 0, "ease-out"), kf(280, 0, -16, 0, "ease-out")).
		k("arm_l", kf(0, 0, 0, 0, ""), kf(280, 0, 0, 36, "ease-out")).
		k("arm_r", kf(0, 0, 0, 0, ""), kf(280, 0, 0, -36, "ease-out"))))
	add("alert_loop", clip(1100, true, 0, "", false, tr().
		k("root", kf(0, 0, -12, 0, ""), kf(400, 0, -8, 0, "ease-in-out"), kf(1100, 0, -12, 0, "ease-in-out"))))
	add("alert_out", clip(340, false, 0, "", false, tr().
		k("root", kf(0, 0, -8, 0, ""), kf(340, 0, 0, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 20, ""), kf(340, 0, 0, 0, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, -20, ""), kf(340, 0, 0, 0, "ease-in-out"))))

	add("quiet_in", clip(480, false, 0, "rest", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(480, 0, 12, 0, "ease-in-out")).
		k("eyes", kfs(0, 1, ""), kfs(480, 0.5, "ease-in-out"))))
	add("quiet_loop", clip(4000, true, 0, "", false, tr().
		k("root", kf(0, 0, 12, 0, ""), kf(2000, 0, 14, 0, "ease-in-out"), kf(4000, 0, 12, 0, "ease-in-out")).
		k("eyes", kfs(0, 0.5, ""), kfs(4000, 0.46, "ease-in-out"))))
	add("quiet_out", clip(420, false, 0, "", false, tr().
		k("root", kf(0, 0, 12, 0, ""), kf(420, 0, 0, 0, "ease-in-out")).
		k("eyes", kfs(0, 0.5, ""), kfs(420, 1, "ease-out"))))

	// Enriched state expressions: eyes + mouth variants + brows + ear posture + blush + micro-FX.
	add("expr_calm", clip(1400, true, 0, "", false, tr().
		k("eyes", kfs(0, 1, ""), kfs(700, 0.96, "ease-in-out"), kfs(1400, 1, "ease-in-out")).
		k("ear_l", kf(0, 0, 0, 0, ""), kf(700, 0, 0, -3, "ease-in-out"), kf(1400, 0, 0, 0, "ease-in-out")).
		k("ear_r", kf(0, 0, 0, 0, ""), kf(700, 0, 0, 3, "ease-in-out"), kf(1400, 0, 0, 0, "ease-in-out"))))
	add("expr_curious", clip(1000, true, 0, "", false, tr().
		k("eyes", sc(0, 1.12, 1.12, ""), sc(500, 1.18, 1.16, "ease-in-out"), sc(1000, 1.12, 1.12, "ease-in-out")).
		k("mouth", texKey(0, "rig/mouth-cat.png", 1, 1, ""), texKey(1000, "rig/mouth-cat.png", 1, 1, "")).
		k("ear_l", kf(0, 0, -2, -10, ""), kf(500, 0, -3, -15, "spring"), kf(1000, 0, -2, -10, "ease-in-out")).
		k("ear_r", kf(0, 0, 0, 6, ""), kf(500, 0, -1, 12, "ease-in-out"), kf(1000, 0, 0, 6, "ease-in-out")).
		k("brow_l", kf(0, 0, -2, -8, ""), kf(500, 0, -3, -12, "ease-in-out"), kf(1000, 0, -2, -8, "ease-in-out")).
		k("brow_r", kf(0, 0, -1, 4, ""), kf(1000, 0, -1, 4, "")).
		k("fx", fxKey(0, "rig/fx-question.png", 0, 2, 0.85, 0.85, 0.85, ""), fxKey(500, "rig/fx-question.png", 0, -3, 1.05, 1.05, 1.0, "spring"), fxKey(1000, "rig/fx-question.png", 0, 2, 0.85, 0.85, 0.85, "ease-in-out"))))
	add("expr_focus", clip(1200, true, 0, "", false, tr().
		k("eyes", sc(0, 0.9, 1.05, ""), sc(600, 0.86, 1.08, "ease-in-out"), sc(1200, 0.9, 1.05, "ease-in-out")).
		k("brow_l", kf(0, 0, 1.5, 10, ""), kf(600, 0, 2, 13, "ease-in-out"), kf(1200, 0, 1.5, 10, "ease-in-out")).
		k("brow_r", kf(0, 0, 1.5, -10, ""), kf(600, 0, 2, -13, "ease-in-out"), kf(1200, 0, 1.5, -10, "ease-in-out")).
		k("ear_l", kf(0, 0, -1, -6, ""), kf(1200, 0, -1, -6, "")).
		k("ear_r", kf(0, 0, -1, 6, ""), kf(1200, 0, -1, 6, ""))))
	add("expr_speak", clip(720, true, 0, "", false, tr().
		k("eyes", kfs(0, 1, ""), kfs(260, 0.9, "ease-in-out"), kfs(720, 1, "ease-in-out")).
		k("mouth", texKey(0, "rig/mouth-open.png", 1, 0.85, ""), texKey(240, "rig/mouth-open.png", 1.12, 1.25, "ease-out"), texKey(500, "rig/mouth-open.png", 0.95, 0.72, "ease-in-out"), texKey(720, "rig/mouth-open.png", 1, 0.85, "ease-in-out")).
		k("blush", alphaKey(0, 1.0, 1.08, 1.08, ""), alphaKey(720, 1.0, 1.08, 1.08, "")).
		k("fx", fxKey(0, "rig/fx-note.png", 0, 2, 0.85, 0.85, 0.75, ""), fxKey(360, "rig/fx-note.png", 3, -5, 1.05, 1.05, 1.0, "ease-out"), fxKey(720, "rig/fx-note.png", 0, 2, 0.85, 0.85, 0.75, "ease-in-out"))))
	add("expr_pleased", clip(1000, true, 0, "", false, tr().
		k("eyes", texKey(0, "rig/eyes-happy.png", 0.96, 0.92, ""), texKey(500, "rig/eyes-happy.png", 1.04, 1.0, "ease-in-out"), texKey(1000, "rig/eyes-happy.png", 0.96, 0.92, "ease-in-out")).
		k("mouth", texKey(0, "rig/mouth-cat.png", 1.05, 1.05, ""), texKey(1000, "rig/mouth-cat.png", 1.05, 1.05, "")).
		k("blush", alphaKey(0, 1.0, 1.25, 1.2, ""), alphaKey(500, 1.0, 1.35, 1.28, "ease-in-out"), alphaKey(1000, 1.0, 1.25, 1.2, "ease-in-out")).
		k("ear_l", kf(0, 0, -2, -12, ""), kf(500, 0, -4, -18, "spring"), kf(1000, 0, -2, -12, "ease-in-out")).
		k("ear_r", kf(0, 0, -2, 12, ""), kf(500, 0, -4, 18, "spring"), kf(1000, 0, -2, 12, "ease-in-out")).
		k("fx", fxKey(0, "rig/fx-sparkle.png", 0, 0, 0.8, 0.8, 0.75, ""), fxKey(500, "rig/fx-sparkle.png", 2, -4, 1.12, 1.12, 1.0, "spring"), fxKey(1000, "rig/fx-sparkle.png", 0, 0, 0.8, 0.8, 0.75, "ease-in-out"))))
	add("expr_concerned", clip(900, true, 0, "", false, tr().
		k("eyes", sc(0, 1.16, 1.08, ""), sc(450, 1.22, 1.12, "ease-in-out"), sc(900, 1.16, 1.08, "ease-in-out")).
		k("brow_l", kf(0, 0, -1, -14, ""), kf(450, 0, -2, -18, "ease-in-out"), kf(900, 0, -1, -14, "ease-in-out")).
		k("brow_r", kf(0, 0, -1, 14, ""), kf(450, 0, -2, 18, "ease-in-out"), kf(900, 0, -1, 14, "ease-in-out")).
		k("ear_l", kf(0, 0, 3, 18, ""), kf(450, 0, 4, 24, "ease-in-out"), kf(900, 0, 3, 18, "ease-in-out")).
		k("ear_r", kf(0, 0, 3, -18, ""), kf(450, 0, 4, -24, "ease-in-out"), kf(900, 0, 3, -18, "ease-in-out")).
		k("blush", alphaKey(0, 0.0, 1, 1, ""), alphaKey(900, 0.0, 1, 1, "")).
		k("fx", fxKey(0, "rig/fx-sweat.png", 0, -2, 0.9, 0.9, 0.9, ""), fxKey(600, "rig/fx-sweat.png", 0, 6, 0.95, 1.05, 1.0, "ease-in"), fxKey(900, "rig/fx-sweat.png", 0, -2, 0.9, 0.9, 0.5, "ease-out"))))
	add("expr_tired", clip(1800, true, 0, "", false, tr().
		k("eyes", kfs(0, 0.58, ""), kfs(900, 0.5, "ease-in-out"), kfs(1800, 0.58, "ease-in-out")).
		k("ear_l", kf(0, 0, 4, 22, ""), kf(900, 0, 5, 26, "ease-in-out"), kf(1800, 0, 4, 22, "ease-in-out")).
		k("ear_r", kf(0, 0, 4, -22, ""), kf(900, 0, 5, -26, "ease-in-out"), kf(1800, 0, 4, -22, "ease-in-out"))))

	// Extended rich companionship expressions.
	add("expr_affectionate", clip(1200, true, 0, "", false, tr().
		k("eyes", texKey(0, "rig/eyes-happy.png", 1.02, 1.0, ""), texKey(600, "rig/eyes-happy.png", 1.08, 1.06, "ease-in-out"), texKey(1200, "rig/eyes-happy.png", 1.02, 1.0, "ease-in-out")).
		k("mouth", texKey(0, "rig/mouth-cat.png", 1.08, 1.12, ""), texKey(600, "rig/mouth-cat.png", 1.14, 1.18, "ease-in-out"), texKey(1200, "rig/mouth-cat.png", 1.08, 1.12, "ease-in-out")).
		k("blush", alphaKey(0, 1.0, 1.45, 1.38, ""), alphaKey(600, 1.0, 1.55, 1.48, "ease-in-out"), alphaKey(1200, 1.0, 1.45, 1.38, "ease-in-out")).
		k("ear_l", kf(0, 0, -2, -10, ""), kf(600, 0, -4, -18, "spring"), kf(1200, 0, -2, -10, "ease-in-out")).
		k("ear_r", kf(0, 0, -2, 10, ""), kf(600, 0, -4, 18, "spring"), kf(1200, 0, -2, 10, "ease-in-out")).
		k("fx", fxKey(0, "rig/fx-heart.png", 0, 3, 0.85, 0.85, 0.8, ""), fxKey(600, "rig/fx-heart.png", 2, -6, 1.18, 1.18, 1.0, "spring"), fxKey(1200, "rig/fx-heart.png", 0, 3, 0.85, 0.85, 0.8, "ease-in-out"))))
	add("expr_excited", clip(900, true, 0, "", false, tr().
		k("eyes", texKey(0, "rig/eyes-star.png", 1.06, 1.06, ""), texKey(450, "rig/eyes-star.png", 1.15, 1.15, "spring"), texKey(900, "rig/eyes-star.png", 1.06, 1.06, "ease-in-out")).
		k("mouth", texKey(0, "rig/mouth-open.png", 1.1, 1.15, ""), texKey(450, "rig/mouth-open.png", 1.18, 1.35, "ease-out"), texKey(900, "rig/mouth-open.png", 1.1, 1.15, "ease-in-out")).
		k("blush", alphaKey(0, 1.0, 1.3, 1.25, ""), alphaKey(900, 1.0, 1.3, 1.25, "")).
		k("ear_l", kf(0, 0, -4, -16, ""), kf(450, 0, -6, -24, "spring"), kf(900, 0, -4, -16, "ease-in-out")).
		k("ear_r", kf(0, 0, -4, 16, ""), kf(450, 0, -6, 24, "spring"), kf(900, 0, -4, 16, "ease-in-out")).
		k("fx", fxKey(0, "rig/fx-sparkle.png", -2, 1, 0.9, 0.9, 0.9, ""), fxKey(450, "rig/fx-sparkle.png", 3, -6, 1.25, 1.25, 1.0, "spring"), fxKey(900, "rig/fx-sparkle.png", -2, 1, 0.9, 0.9, 0.9, "ease-in-out"))))
	add("expr_shy", clip(1400, true, 0, "", false, tr().
		k("eyes", eye(0, -2, 1, 0.96, 0.82, ""), eye(700, -3, 1.5, 0.94, 0.76, "ease-in-out"), eye(1400, -2, 1, 0.96, 0.82, "ease-in-out")).
		k("mouth", texKey(0, "rig/mouth-cat.png", 0.85, 0.85, ""), texKey(1400, "rig/mouth-cat.png", 0.85, 0.85, "")).
		k("blush", alphaKey(0, 1.0, 1.6, 1.5, ""), alphaKey(700, 1.0, 1.72, 1.6, "ease-in-out"), alphaKey(1400, 1.0, 1.6, 1.5, "ease-in-out")).
		k("ear_l", kf(0, 0, 3, 18, ""), kf(700, 0, 4, 22, "ease-in-out"), kf(1400, 0, 3, 18, "ease-in-out")).
		k("ear_r", kf(0, 0, 3, -18, ""), kf(700, 0, 4, -22, "ease-in-out"), kf(1400, 0, 3, -18, "ease-in-out")).
		k("fx", fxKey(0, "rig/fx-heart.png", 0, 2, 0.75, 0.75, 0.65, ""), fxKey(700, "rig/fx-heart.png", 1, -3, 0.92, 0.92, 0.9, "ease-in-out"), fxKey(1400, "rig/fx-heart.png", 0, 2, 0.75, 0.75, 0.65, "ease-in-out"))))
	add("expr_sleepy", clip(2200, true, 0, "", false, tr().
		k("eyes", texKey(0, "rig/eyes-sleepy.png", 1.0, 0.92, ""), texKey(1100, "rig/eyes-sleepy.png", 1.0, 0.82, "ease-in-out"), texKey(2200, "rig/eyes-sleepy.png", 1.0, 0.92, "ease-in-out")).
		k("mouth", mouthKey(0, 0, 0.55, ""), mouthKey(1100, 0.6, 0.75, "ease-in-out"), mouthKey(2200, 0, 0.55, "ease-in-out")).
		k("ear_l", kf(0, 0, 5, 28, ""), kf(1100, 0, 6, 32, "ease-in-out"), kf(2200, 0, 5, 28, "ease-in-out")).
		k("ear_r", kf(0, 0, 5, -28, ""), kf(1100, 0, 6, -32, "ease-in-out"), kf(2200, 0, 5, -28, "ease-in-out")).
		k("fx", fxKey(0, "rig/fx-zzz.png", 0, 4, 0.8, 0.8, 0.45, ""), fxKey(1100, "rig/fx-zzz.png", 4, -6, 1.08, 1.08, 0.95, "ease-in-out"), fxKey(2200, "rig/fx-zzz.png", 6, -12, 0.85, 0.85, 0.35, "ease-in-out"))))
	add("expr_playful", clip(1000, true, 0, "", false, tr().
		k("eyes", sc(0, 1.08, 1.05, ""), sc(500, 1.12, 0.88, "ease-in-out"), sc(1000, 1.08, 1.05, "ease-in-out")).
		k("mouth", texKey(0, "rig/mouth-cat.png", 1.12, 1.16, ""), texKey(1000, "rig/mouth-cat.png", 1.12, 1.16, "")).
		k("ear_l", kf(0, 0, -2, -16, ""), kf(500, 0, 0, 8, "spring"), kf(1000, 0, -2, -16, "ease-in-out")).
		k("ear_r", kf(0, 0, 0, -8, ""), kf(500, 0, -3, 18, "spring"), kf(1000, 0, 0, -8, "ease-in-out")).
		k("fx", fxKey(0, "rig/fx-sparkle.png", 0, 0, 0.85, 0.85, 0.85, ""), fxKey(500, "rig/fx-sparkle.png", 3, -5, 1.1, 1.1, 1.0, "spring"), fxKey(1000, "rig/fx-sparkle.png", 0, 0, 0.85, 0.85, 0.85, "ease-in-out"))))
	add("expr_surprised", clip(800, true, 0, "", false, tr().
		k("eyes", sc(0, 1.24, 1.24, ""), sc(400, 1.3, 1.28, "spring"), sc(800, 1.24, 1.24, "ease-in-out")).
		k("mouth", texKey(0, "rig/mouth-open.png", 0.78, 1.18, ""), texKey(800, "rig/mouth-open.png", 0.78, 1.18, "")).
		k("brow_l", kf(0, 0, -4, -14, ""), kf(800, 0, -4, -14, "")).
		k("brow_r", kf(0, 0, -4, 14, ""), kf(800, 0, -4, 14, "")).
		k("ear_l", kf(0, 0, -5, -20, ""), kf(800, 0, -5, -20, "")).
		k("ear_r", kf(0, 0, -5, 20, ""), kf(800, 0, -5, 20, "")).
		k("fx", fxKey(0, "rig/fx-question.png", 0, -2, 1.1, 1.1, 1.0, ""), fxKey(400, "rig/fx-question.png", 0, -6, 1.22, 1.22, 1.0, "spring"), fxKey(800, "rig/fx-question.png", 0, -2, 1.1, 1.1, 1.0, "ease-in-out"))))

	// Three additional expressive idle behaviors: playful twirl, cozy nap, curious ear twitch.
	add("idle_twirl_in", clip(360, false, 0, "play", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(140, 0, 6, 0, "ease-out"), kf(360, 0, -10, 0, "spring")).
		k("torso", kf(0, 0, 0, 0, ""), kf(360, 0, 0, -12, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 0, ""), kf(360, 0, -4, 108, "spring")).
		k("arm_r", kf(0, 0, 0, 0, ""), kf(360, 0, -4, -108, "spring"))))
	add("idle_twirl_loop", clip(1200, true, 0, "", false, tr().
		k("root", kf(0, 0, -10, 0, ""), kf(300, 5, -18, 0, "ease-in-out"), kf(600, 0, -8, 0, "ease-in-out"), kf(900, -5, -18, 0, "ease-in-out"), kf(1200, 0, -10, 0, "ease-in-out")).
		k("torso", kf(0, 0, 0, -12, ""), kf(300, 0, 0, 14, "ease-in-out"), kf(600, 0, 0, -12, "ease-in-out"), kf(900, 0, 0, 14, "ease-in-out"), kf(1200, 0, 0, -12, "ease-in-out")).
		k("head", kf(0, 0, 0, 6, ""), kf(300, 0, 0, -8, "ease-in-out"), kf(600, 0, 0, 6, "ease-in-out"), kf(900, 0, 0, -8, "ease-in-out"), kf(1200, 0, 0, 6, "ease-in-out")).
		k("arm_l", kf(0, 0, -4, 108, ""), kf(600, 0, -6, 138, "ease-in-out"), kf(1200, 0, -4, 108, "ease-in-out")).
		k("arm_r", kf(0, 0, -4, -108, ""), kf(600, 0, -6, -138, "ease-in-out"), kf(1200, 0, -4, -108, "ease-in-out"))))
	add("idle_twirl_out", clip(380, false, 0, "", false, tr().
		k("root", kf(0, 0, -10, 0, ""), kf(200, 0, 4, 0, "ease-out"), kf(380, 0, 0, 0, "ease-in-out")).
		k("torso", kf(0, 0, 0, -12, ""), kf(380, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, 0, 0, 6, ""), kf(380, 0, 0, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, -4, 108, ""), kf(380, 0, 0, 0, "ease-in-out")).
		k("arm_r", kf(0, 0, -4, -108, ""), kf(380, 0, 0, 0, "ease-in-out"))))

	add("idle_nap_in", clip(620, false, 0, "yawn", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(260, 0, -4, 0, "ease-out"), kf(620, 0, 18, 0, "ease-in-out")).
		k("torso", kf(0, 0, 0, 0, ""), kf(620, 0, 0, 8, "ease-in-out")).
		k("head", kf(0, 0, 0, 0, ""), kf(620, 2, 5, 16, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 0, ""), kf(620, 2, 4, 18, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, 0, ""), kf(620, -2, 4, -18, "ease-in-out"))))
	add("idle_nap_loop", clip(3200, true, 0, "", false, tr().
		k("root", kf(0, 0, 18, 0, ""), kf(1600, 0, 21, 0, "ease-in-out"), kf(3200, 0, 18, 0, "ease-in-out")).
		k("torso", kf(0, 0, 0, 8, ""), kf(1600, 0, 0, 10, "ease-in-out"), kf(3200, 0, 0, 8, "ease-in-out")).
		k("head", kf(0, 2, 5, 16, ""), kf(1600, 3, 7, 20, "ease-in-out"), kf(3200, 2, 5, 16, "ease-in-out")).
		k("arm_l", kf(0, 2, 4, 18, ""), kf(3200, 2, 4, 18, "")).
		k("arm_r", kf(0, -2, 4, -18, ""), kf(3200, -2, 4, -18, ""))))
	add("idle_nap_out", clip(520, false, 0, "", false, tr().
		k("root", kf(0, 0, 18, 0, ""), kf(280, 0, -4, 0, "ease-out"), kf(520, 0, 0, 0, "ease-in-out")).
		k("torso", kf(0, 0, 0, 8, ""), kf(520, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, 2, 5, 16, ""), kf(520, 0, 0, 0, "ease-in-out")).
		k("arm_l", kf(0, 2, 4, 18, ""), kf(520, 0, 0, 0, "ease-in-out")).
		k("arm_r", kf(0, -2, 4, -18, ""), kf(520, 0, 0, 0, "ease-in-out"))))

	add("idle_ear_twitch_in", clip(320, false, 0, "", false, tr().
		k("head", kf(0, 0, 0, 0, ""), kf(320, 0, -1, -10, "ease-out")).
		k("ear_l", kf(0, 0, 0, 0, ""), kf(160, 0, -3, -24, "spring"), kf(320, 0, -1, -8, "ease-in-out")).
		k("ear_r", kf(0, 0, 0, 0, ""), kf(320, 0, 0, 6, "ease-in-out"))))
	add("idle_ear_twitch_loop", clip(1400, true, 0, "", false, tr().
		k("head", kf(0, 0, -1, -10, ""), kf(700, 0, -2, -14, "ease-in-out"), kf(1400, 0, -1, -10, "ease-in-out")).
		k("ear_l", kf(0, 0, -1, -8, ""), kf(320, 0, -4, -26, "spring"), kf(620, 0, -1, -6, "ease-in-out"), kf(1400, 0, -1, -8, "ease-in-out")).
		k("ear_r", kf(0, 0, 0, 6, ""), kf(900, 0, -3, 24, "spring"), kf(1200, 0, 0, 8, "ease-in-out"), kf(1400, 0, 0, 6, "ease-in-out"))))
	add("idle_ear_twitch_out", clip(300, false, 0, "", false, tr().
		k("head", kf(0, 0, -1, -10, ""), kf(300, 0, 0, 0, "ease-in-out")).
		k("ear_l", kf(0, 0, -1, -8, ""), kf(300, 0, 0, 0, "ease-in-out")).
		k("ear_r", kf(0, 0, 0, 6, ""), kf(300, 0, 0, 0, "ease-in-out"))))

	// Nurturing / companionship care reaction clips.
	add("react_care_pet", clip(1400, false, 0, "purr", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(320, 0, 6, 0, "ease-out"), kf(760, 0, 4, 0, "ease-in-out"), kf(1400, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, 0, 0, 0, ""), kf(320, 0, 3, -14, "ease-out"), kf(760, 0, 2, 12, "ease-in-out"), kf(1120, 0, 1, -6, "ease-in-out"), kf(1400, 0, 0, 0, "ease-in-out")).
		k("ear_l", kf(0, 0, 0, 0, ""), kf(360, 0, 3, 20, "ease-out"), kf(920, 0, -2, -12, "spring"), kf(1400, 0, 0, 0, "ease-in-out")).
		k("ear_r", kf(0, 0, 0, 0, ""), kf(360, 0, 3, -20, "ease-out"), kf(920, 0, -2, 12, "spring"), kf(1400, 0, 0, 0, "ease-in-out")).
		k("tail", kf(0, 0, 0, 0, ""), kf(300, 0, 0, 28, "ease-out"), kf(640, 0, 0, -22, "ease-in-out"), kf(980, 0, 0, 24, "ease-in-out"), kf(1400, 0, 0, 0, "ease-in-out"))))
	add("react_care_feed", clip(1300, false, 0, "eat", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(200, 0, -14, 0, "spring"), kf(480, 0, 4, 0, "bounce"), kf(820, 0, -10, 0, "spring"), kf(1300, 0, 0, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 0, ""), kf(320, 6, -12, 92, "spring"), kf(920, 6, -10, 82, "ease-in-out"), kf(1300, 0, 0, 0, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, 0, ""), kf(320, -6, -12, -92, "spring"), kf(920, -6, -10, -82, "ease-in-out"), kf(1300, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, 0, 0, 0, ""), kf(320, 0, 2, -6, "ease-out"), kf(640, 0, -2, 6, "ease-in-out"), kf(960, 0, 1, -4, "ease-in-out"), kf(1300, 0, 0, 0, "ease-in-out"))))
	add("react_care_play", clip(1360, false, 0, "play", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(180, 0, 8, 0, "ease-out"), kf(460, 10, -34, 0, "spring"), kf(860, -10, -24, 0, "ease-in-out"), kf(1120, 0, 6, 0, "bounce"), kf(1360, 0, 0, 0, "ease-in-out")).
		k("torso", kf(0, 0, 0, 0, ""), kf(460, 0, 0, 14, "ease-out"), kf(860, 0, 0, -14, "ease-in-out"), kf(1360, 0, 0, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 0, ""), kf(460, 0, -4, 146, "spring"), kf(960, 0, -2, 118, "ease-in-out"), kf(1360, 0, 0, 0, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, 0, ""), kf(460, 0, -4, -146, "spring"), kf(960, 0, -2, -118, "ease-in-out"), kf(1360, 0, 0, 0, "ease-in-out")).
		k("leg_l", kf(0, 0, 0, 0, ""), kf(460, 0, -8, 24, "ease-out"), kf(1360, 0, 0, 0, "ease-in-out")).
		k("leg_r", kf(0, 0, 0, 0, ""), kf(460, 0, -8, -24, "ease-out"), kf(1360, 0, 0, 0, "ease-in-out"))))
	add("react_care_nap", clip(1500, false, 0, "yawn", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(380, 0, -12, 0, "ease-out"), kf(960, 0, 16, 0, "ease-in-out"), kf(1500, 0, 0, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 0, ""), kf(380, 0, 0, 136, "ease-out"), kf(960, 0, 4, 16, "ease-in-out"), kf(1500, 0, 0, 0, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, 0, ""), kf(380, 0, 0, -136, "ease-out"), kf(960, 0, 4, -16, "ease-in-out"), kf(1500, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, 0, 0, 0, ""), kf(380, 0, -2, -8, "ease-out"), kf(960, 2, 5, 16, "ease-in-out"), kf(1500, 0, 0, 0, "ease-in-out"))))
	add("react_stage_levelup", clip(1400, false, 0, "level_up", false, tr().
		k("root", kf(0, 0, 4, 0, ""), kf(180, 0, 12, 0, "ease-out"), kf(520, 0, -48, 0, "spring"), kf(960, 0, -12, 0, "ease-in-out"), kf(1200, 0, 8, 0, "bounce"), kf(1400, 0, 0, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 0, ""), kf(520, 0, -6, 158, "spring"), kf(1400, 0, 0, 0, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, 0, ""), kf(520, 0, -6, -158, "spring"), kf(1400, 0, 0, 0, "ease-in-out")).
		k("leg_l", kf(0, 0, 0, 0, ""), kf(520, 0, -10, 26, "ease-out"), kf(1400, 0, 0, 0, "ease-in-out")).
		k("leg_r", kf(0, 0, 0, 0, ""), kf(520, 0, -10, -26, "ease-out"), kf(1400, 0, 0, 0, "ease-in-out"))))

	add("gaze_wander", clip(2600, true, 0, "", false, tr().k("eyes", kf(0, 0, 0, 0, ""), kf(700, -3, 0, 0, "ease-in-out"), kf(1600, 3, -1, 0, "ease-in-out"), kf(2600, 0, 0, 0, "ease-in-out"))))
	add("gaze_left", clip(800, true, 0, "", false, tr().k("eyes", kf(0, -3, 0, 0, ""), kf(800, -4, 0, 0, "ease-in-out"))))
	add("gaze_right", clip(800, true, 0, "", false, tr().k("eyes", kf(0, 3, 0, 0, ""), kf(800, 4, 0, 0, "ease-in-out"))))
	add("gaze_up", clip(900, true, 0, "", false, tr().k("eyes", kf(0, 0, -3, 0, ""), kf(900, 1, -4, 0, "ease-in-out"))))
	add("gaze_center", clip(800, true, 0, "", false, tr().k("eyes", kf(0, 0, 0, 0, ""), kf(800, 1, 0, 0, "ease-in-out"))))

	add("secondary_idle", clip(2400, true, 0, "", false, liveMouse(secondaryMotion(2400, 10, 20), 2400)))
	add("secondary_listen", clip(1500, true, 0, "", false, liveMouse(secondaryMotion(1500, 16, 26), 1500)))
	add("secondary_think", clip(1800, true, 0, "", false, liveMouse(secondaryMotion(1800, 8, 14), 1800)))
	add("secondary_speak", clip(1100, true, 0, "", false, liveMouse(secondaryMotion(1100, 22, 30), 1100)))
	add("secondary_done", clip(900, true, 0, "", false, liveMouse(secondaryMotion(900, 26, 34), 900)))
	add("secondary_alert", clip(800, true, 0, "", false, liveMouse(secondaryMotion(800, 6, 10), 800)))
	add("secondary_quiet", clip(3200, true, 0, "", false, liveMouse(secondaryMotion(3200, 4, 8), 3200)))

	add("react_click_greet", clip(980, false, 0, "greet", false, tr().
		k("root", kf(0, 0, 2, 0, ""), kf(180, 0, 8, 0, "ease-out"), kf(460, 0, -18, 0, "spring"), kf(980, 0, 0, 0, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, 0, ""), kf(460, 0, 0, -150, "spring"), kf(720, 0, 0, -110, "ease-in-out"), kf(980, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, 0, 0, 0, ""), kf(460, 0, 0, 8, "ease-out"), kf(980, 0, 0, 0, "ease-in-out"))))
	add("react_click_notice", clip(760, false, 0, "notice", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(200, 0, -8, 0, "spring"), kf(760, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, 0, 0, 0, ""), kf(220, 0, 0, -12, "ease-out"), kf(760, 0, 0, 0, "ease-in-out"))))
	add("react_hover_peek", clip(900, false, 0, "notice", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(240, 8, -8, 0, "ease-out"), kf(620, -4, -3, 0, "ease-in-out"), kf(900, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, 0, 0, 0, ""), kf(240, 2, 0, 22, "ease-out"), kf(620, -2, 0, -12, "ease-in-out"), kf(900, 0, 0, 0, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, 0, ""), kf(300, 0, -4, -46, "ease-out"), kf(900, 0, 0, 0, "ease-in-out"))))
	add("react_hover_blink", clip(520, false, 0, "blink", false, tr().
		k("eyes", kfs(0, 1, ""), kfs(90, 0.16, "ease-out"), kfs(220, 1, "ease-out"), kfs(520, 1, ""))))
	// The brace reaches a picked-up pose and holds it. A one-shot that ends
	// while the button is still down would drop her back into a walk. The
	// release starts on that same pose so the drop reads as one motion.
	add("react_drag_brace", clip(60000, false, 0, "brace", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(320, 0, -36, 0, "ease-out"), kf(60000, 0, -36, 0, "")).
		k("head", kf(0, 0, 0, 0, ""), kf(320, 0, -2, 16, "ease-out"), kf(60000, 0, -2, 16, "")).
		k("arm_l", kf(0, 0, 0, 0, ""), kf(320, 0, -6, 80, "ease-out"), kf(60000, 0, -6, 80, "")).
		k("arm_r", kf(0, 0, 0, 0, ""), kf(320, 0, -6, -80, "ease-out"), kf(60000, 0, -6, -80, "")).
		k("leg_l", kf(0, 0, 0, 0, ""), kf(320, 0, -8, 26, "ease-out"), kf(60000, 0, -8, 26, "")).
		k("leg_r", kf(0, 0, 0, 0, ""), kf(320, 0, -8, -26, "ease-out"), kf(60000, 0, -8, -26, ""))))
	add("react_drag_release", clip(760, false, 0, "release", false, tr().
		k("root", kf(0, 0, -36, 0, ""), kf(160, 0, -50, 0, "ease-out"), kf(420, 0, 8, 0, "bounce"), kf(760, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, 0, -2, 16, ""), kf(760, 0, 0, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, -6, 80, ""), kf(760, 0, 0, 0, "ease-in-out")).
		k("arm_r", kf(0, 0, -6, -80, ""), kf(760, 0, 0, 0, "ease-in-out")).
		k("leg_l", kf(0, 0, -8, 26, ""), kf(760, 0, 0, 0, "ease-in-out")).
		k("leg_r", kf(0, 0, -8, -26, ""), kf(760, 0, 0, 0, "ease-in-out"))))
	add("react_task_focus", clip(860, false, 0, "focus", false, tr().
		k("head", kf(0, 0, 0, 0, ""), kf(300, 2, -4, 6, "ease-out"), kf(860, 0, 0, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 0, ""), kf(400, 4, -8, 40, "ease-out"), kf(860, 0, 0, 0, "ease-in-out"))))
	add("react_task_listen", clip(920, false, 0, "notice", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(280, 0, -14, 0, "ease-out"), kf(920, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, 0, 0, 0, ""), kf(260, 0, -6, -10, "ease-out"), kf(920, 0, 0, 0, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, 0, ""), kf(360, 0, -6, -70, "ease-out"), kf(920, 0, 0, 0, "ease-in-out"))))
	add("react_task_celebrate", clip(1100, false, 0, "celebrate", false, tr().
		k("root", kf(0, 0, 2, 0, ""), kf(180, 0, 10, 0, "ease-out"), kf(480, 0, -40, 0, "spring"), kf(780, 0, -8, 0, "ease-in-out"), kf(1100, 0, 0, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 0, ""), kf(480, 0, 0, 150, "spring"), kf(1100, 0, 0, 0, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, 0, ""), kf(480, 0, 0, -150, "spring"), kf(1100, 0, 0, 0, "ease-in-out"))))
	add("react_task_settle", clip(820, false, 0, "land", false, tr().
		k("root", kf(0, 0, -6, 0, ""), kf(280, 0, 6, 0, "ease-in-out"), kf(820, 0, 0, 0, "ease-in-out"))))
	add("react_task_concern", clip(900, false, 0, "concern", false, tr().
		k("torso", kf(0, 0, 0, 0, ""), kf(360, 0, 0, 28, "ease-in-out"), kf(900, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, 0, 0, 0, ""), kf(360, 0, 2, 12, "ease-in-out"), kf(900, 0, 0, 0, "ease-in-out"))))
	add("react_long_idle_rest", clip(1200, false, 0, "rest", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(400, 0, 12, 0, "ease-in-out"), kf(900, 0, 8, 0, "ease-in-out"), kf(1200, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, 0, 0, 0, ""), kf(500, 0, 2, 5, "ease-in-out"), kf(1200, 0, 0, 0, "ease-in-out")).
		k("tail", kf(0, 0, 0, 0, ""), kf(500, 0, 2, 14, "ease-in-out"), kf(1200, 0, 0, 0, "ease-in-out")).
		k("eyes", kfs(0, 1, ""), kfs(500, 0.4, "ease-in-out"), kfs(1000, 0.7, "ease-out"), kfs(1200, 1, "ease-in-out"))))
	// Sulk and pout are host-chosen long_idle clips. They are not extra
	// events, and they are not in the weighted reaction pool, so the
	// renderer's own 20s rest does not randomly play the stronger pose.
	// The mouth lives on expr_wait / expr_sulk / expr_pout, which the host
	// holds for the whole complaint. These body clips announce it, then
	// return every bone to the neutral pose. The smile texture turns into
	// a frown only when its scale is negative, so the body does not also
	// scale the mouth.
	add("react_long_idle_sulk", clip(1400, false, 0, "", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(180, 0, -4, 0, "ease-out"), kf(700, 0, 18, 0, "ease-in-out"), kf(1400, 0, 0, 0, "ease-in-out")).
		k("torso", kf(0, 0, 0, 0, ""), kf(200, 0, 0, -3, "ease-out"), kf(760, 0, 0, 10, "ease-in-out"), kf(1400, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, 0, 0, 0, ""), kf(420, 0, 1, 0, "ease-out"), kf(860, 0, 4, 16, "ease-in-out"), kf(1400, 0, 0, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 0, ""), kf(220, 0, 2, -10, "ease-out"), kf(860, 0, 6, 24, "ease-in-out"), kf(1400, 0, 0, 0, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, 0, ""), kf(220, 0, 2, 8, "ease-out"), kf(860, 0, 6, -20, "ease-in-out"), kf(1400, 0, 0, 0, "ease-in-out")).
		k("tail", kf(0, 0, 0, 0, ""), kf(200, 0, -2, -6, "ease-out"), kf(860, 0, 4, 22, "ease-in-out"), kf(1400, 0, 0, 0, "ease-in-out")).
		k("eyes", kfs(0, 1, ""), kfs(860, 0.45, "ease-in-out"), kfs(1400, 1, "ease-in-out"))))
	add("react_long_idle_pout", clip(1600, false, 0, "", false, tr().
		k("root", kf(0, 0, 0, 0, ""), kf(160, 0, -5, 0, "ease-out"), kf(900, -6, 16, 0, "ease-in-out"), kf(1600, 0, 0, 0, "ease-in-out")).
		k("torso", kf(0, 0, 0, 0, ""), kf(180, 0, 0, -4, "ease-out"), kf(980, 0, 0, 14, "ease-in-out"), kf(1600, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, 0, 0, 0, ""), kf(400, 0, 0, -4, "ease-out"), kf(1040, -6, 2, -26, "ease-in-out"), kf(1600, 0, 0, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 0, ""), kf(220, 0, 0, -8, "ease-out"), kf(1040, 0, 4, 32, "ease-in-out"), kf(1600, 0, 0, 0, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, 0, ""), kf(220, 0, 0, 8, "ease-out"), kf(1040, 0, 4, -28, "ease-in-out"), kf(1600, 0, 0, 0, "ease-in-out")).
		k("tail", kf(0, 0, 0, 0, ""), kf(200, 0, -2, -8, "ease-out"), kf(1040, 0, 6, 30, "ease-in-out"), kf(1600, 0, 0, 0, "ease-in-out")).
		k("eyes", kfs(0, 1, ""), kfs(1040, 0.4, "ease-in-out"), kfs(1600, 1, "ease-in-out"))))
	// Faces for the complaint. The host holds one until the sentence clears.
	// They are not states and not long_idle reactions. Negative mouth scale
	// turns the smile texture over.
	add("expr_wait", clip(1600, true, 0, "", false, tr().
		k("eyes", eye(0, 0, 1, 1, 0.7, ""), eye(800, 0, 1.4, 1.02, 0.6, "ease-in-out"), eye(1600, 0, 1, 1, 0.7, "ease-in-out")).
		k("mouth", mouthKey(0, 0, 0.42, ""), mouthKey(800, 0.4, 0.32, "ease-in-out"), mouthKey(1600, 0, 0.42, "ease-in-out")).
		k("ear_l", kf(0, 0, 2, 12, ""), kf(1600, 0, 2, 12, "")).
		k("ear_r", kf(0, 0, 2, -12, ""), kf(1600, 0, 2, -12, ""))))
	add("expr_sulk", clip(1400, true, 0, "", false, tr().
		k("eyes", eye(0, -1.5, 0.6, 1.04, 0.4, ""), eye(700, -2, 1, 1.06, 0.34, "ease-in-out"), eye(1400, -1.5, 0.6, 1.04, 0.4, "ease-in-out")).
		k("mouth", mouthKey(0, 0.4, -0.95, ""), mouthKey(700, 0.8, -1.05, "ease-in-out"), mouthKey(1400, 0.4, -0.95, "ease-in-out")).
		k("brow_l", kf(0, 0, 1.5, 14, ""), kf(1400, 0, 1.5, 14, "")).
		k("brow_r", kf(0, 0, 1.5, -14, ""), kf(1400, 0, 1.5, -14, "")).
		k("ear_l", kf(0, 0, 4, 24, ""), kf(1400, 0, 4, 24, "")).
		k("ear_r", kf(0, 0, 4, -24, ""), kf(1400, 0, 4, -24, "")).
		k("blush", alphaKey(0, 0.0, 1, 1, ""), alphaKey(1400, 0.0, 1, 1, ""))))
	add("expr_pout", clip(1200, true, 0, "", false, tr().
		k("eyes", eye(0, -1, 1.6, 1.08, 0.32, ""), eye(600, -1.4, 2, 1.1, 0.26, "ease-in-out"), eye(1200, -1, 1.6, 1.08, 0.32, "ease-in-out")).
		k("mouth", mouthKey(0, 1, -1.15, ""), mouthKey(600, 1.4, -1.25, "ease-in-out"), mouthKey(1200, 1, -1.15, "ease-in-out")).
		k("brow_l", kf(0, 0, 2, 18, ""), kf(1200, 0, 2, 18, "")).
		k("brow_r", kf(0, 0, 2, -18, ""), kf(1200, 0, 2, -18, "")).
		k("ear_l", kf(0, 0, 5, 30, ""), kf(1200, 0, 5, 30, "")).
		k("ear_r", kf(0, 0, 5, -30, ""), kf(1200, 0, 5, -30, "")).
		k("blush", alphaKey(0, 1.0, 1.25, 1.2, ""), alphaKey(1200, 1.0, 1.25, 1.2, ""))))

	// Head tilts are authored on the body clips. The braids counter-rotate
	// here so a nod does not swing the whole plait as one rigid piece.
	// Secondary sway is a separate clip and adds on top at render time.
	hangHair(clips)

	return &petpack.Rig{
		Version: 1,
		Bones: []petpack.RigBone{
			{Name: "root", X: 128, Y: 150},
			{Name: "hip", Parent: "root", Y: 34},
			{Name: "torso", Parent: "hip", Y: -34},
			{Name: "head", Parent: "torso", Y: -50},
			// Independent expressive cat ears anchored at their skull base.
			{Name: "ear_l", Parent: "head", X: -24, Y: -20},
			{Name: "ear_r", Parent: "head", X: 24, Y: -20},
			// Side locks follow the old hairline: the root sits inside the hair
			// mass and the strand falls past the jaw. Rest rotation opens them
			// a little. Slot names match the bones so a track is not applied twice.
			{Name: "braid_l", Parent: "head", X: -22, Y: -2, Rotate: 6},
			{Name: "braid_l_tip", Parent: "braid_l", Y: 22},
			{Name: "braid_r", Parent: "head", X: 24, Y: -4, Rotate: -7},
			{Name: "braid_r_tip", Parent: "braid_r", Y: 24},
			{Name: "blush", Parent: "head", Y: 10},
			{Name: "eyes", Parent: "head", Y: -6},
			{Name: "brow_l", Parent: "head", X: -10, Y: -10},
			{Name: "brow_r", Parent: "head", X: 10, Y: -10},
			{Name: "mouth", Parent: "head", Y: 14},
			{Name: "fx", Parent: "head", X: 32, Y: -32},
			{Name: "arm_l", Parent: "torso", X: -28, Y: -22},
			{Name: "arm_r", Parent: "torso", X: 28, Y: -22},
			{Name: "leg_l", Parent: "hip", X: -8, Y: 2},
			{Name: "leg_r", Parent: "hip", X: 8, Y: 2},
			{Name: "tail", Parent: "hip", X: 4, Y: -8, Rotate: -20},
			{Name: "mouse", Parent: "root", X: -52, Y: 78},
		},
		Slots: []petpack.RigSlot{
			{Name: "tail", Bone: "tail", Texture: "rig/tail.png", Z: 0},
			{Name: "leg_l", Bone: "leg_l", Texture: "rig/leg-l.png", Z: 1},
			{Name: "leg_r", Bone: "leg_r", Texture: "rig/leg-r.png", Z: 1},
			{Name: "torso", Bone: "torso", Texture: "rig/torso.png", Z: 2},
			{Name: "arm_l", Bone: "arm_l", Texture: "rig/arm-l.png", Z: 3},
			{Name: "arm_r", Bone: "arm_r", Texture: "rig/arm-r.png", Z: 3},
			// Behind the head so the roots tuck into the hair, in front of the dress.
			{Name: "braid_l", Bone: "braid_l", Texture: "rig/braid.png", Z: 3},
			{Name: "braid_l_tip", Bone: "braid_l_tip", Texture: "rig/braid-tip.png", Z: 3},
			{Name: "braid_r", Bone: "braid_r", Texture: "rig/braid.png", ScaleX: -1, Z: 3},
			{Name: "braid_r_tip", Bone: "braid_r_tip", Texture: "rig/braid-tip.png", ScaleX: -1, Z: 3},
			{Name: "ear_l", Bone: "ear_l", Texture: "rig/ear-l.png", PivotX: 0.5, PivotY: 0.78, Z: 4},
			{Name: "ear_r", Bone: "ear_r", Texture: "rig/ear-r.png", PivotX: 0.5, PivotY: 0.78, Z: 4},
			{Name: "head", Bone: "head", Texture: "rig/head.png", Z: 4},
			{Name: "blush", Bone: "blush", Texture: "rig/blush.png", Z: 5},
			{Name: "mouth", Bone: "mouth", Texture: "rig/mouth.png", Z: 5},
			{Name: "eyes", Bone: "eyes", Texture: "rig/eyes.png", Z: 6},
			{Name: "brow_l", Bone: "brow_l", Texture: "rig/brow.png", Z: 6},
			{Name: "brow_r", Bone: "brow_r", Texture: "rig/brow.png", ScaleX: -1, Z: 6},
			{Name: "fx", Bone: "fx", Texture: "rig/fx-empty.png", Z: 8},
			{Name: "mouse_charm", Bone: "arm_l", Texture: "rig/mouse-charm.png", Y: 70, Z: 7},
			{Name: "slipper_l", Bone: "leg_l", Texture: "rig/slipper.png", Y: 54, Z: 3},
			{Name: "slipper_r", Bone: "leg_r", Texture: "rig/slipper.png", Y: 54, ScaleX: -1, Z: 3},
			{Name: "mouse_pet", Bone: "mouse", Texture: "rig/mouse-pet.png", Z: 7},
		},
		Springs: []petpack.RigSpring{
			{Bone: "ear_l", Stiffness: 220, Damping: 14, MaxAngle: 16, DragFactor: 0.65, WindAmp: 1.2, WindFreq: 0.7},
			{Bone: "ear_r", Stiffness: 220, Damping: 14, MaxAngle: 16, DragFactor: 0.65, WindAmp: 1.2, WindFreq: 0.75},
			{Bone: "braid_l", Stiffness: 130, Damping: 10, MaxAngle: 24, DragFactor: 0.85, Gravity: 0.35, WindAmp: 1.8, WindFreq: 0.55},
			{Bone: "braid_l_tip", Stiffness: 105, Damping: 8, MaxAngle: 32, DragFactor: 1.05, Gravity: 0.4, WindAmp: 2.6, WindFreq: 0.65},
			{Bone: "braid_r", Stiffness: 130, Damping: 10, MaxAngle: 24, DragFactor: 0.85, Gravity: 0.35, WindAmp: 1.8, WindFreq: 0.58},
			{Bone: "braid_r_tip", Stiffness: 105, Damping: 8, MaxAngle: 32, DragFactor: 1.05, Gravity: 0.4, WindAmp: 2.6, WindFreq: 0.68},
			{Bone: "tail", Stiffness: 115, Damping: 9, MaxAngle: 26, DragFactor: 0.8, WindAmp: 2.2, WindFreq: 0.5},
		},
		Clips: clips,
	}
}

func singIn() petpack.RigClip {
	return clip(400, false, 0, "", false, tr().
		k("root", kf(0, 0, 2, 0, ""), kf(400, 0, -8, 0, "ease-out")).
		k("arm_l", kf(0, 0, 0, 0, ""), kf(400, 0, 0, 120, "ease-out")).
		k("arm_r", kf(0, 0, 0, 0, ""), kf(400, 0, 0, -110, "ease-out")).
		k("mouth", kfs(0, 0.7, ""), kfs(400, 1.35, "ease-out")).
		k("torso", kf(0, 0, 0, 0, ""), kf(400, 0, 0, 8, "ease-in-out")))
}

func singLoop(cue string) petpack.RigClip {
	return clip(1280, true, 0, cue, true, tr().
		k("root", kf(0, 0, -8, 0, ""), kf(320, 0, -18, 0, "ease-in-out"), kf(640, 0, -6, 0, "ease-in-out"), kf(960, 0, -16, 0, "ease-in-out"), kf(1280, 0, -8, 0, "ease-in-out")).
		k("torso", kf(0, 0, 0, 8, ""), kf(320, 0, 0, -14, "ease-in-out"), kf(640, 0, 0, 16, "ease-in-out"), kf(960, 0, 0, -10, "ease-in-out"), kf(1280, 0, 0, 8, "ease-in-out")).
		k("head", kf(0, 0, 0, -4, ""), kf(320, 0, 0, 10, "ease-in-out"), kf(640, 0, 0, -8, "ease-in-out"), kf(1280, 0, 0, -4, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 120, ""), kf(400, 0, -6, 156, "ease-in-out"), kf(800, 0, 0, 100, "ease-in-out"), kf(1280, 0, 0, 120, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, -110, ""), kf(480, 0, -4, -150, "ease-in-out"), kf(900, 0, 0, -90, "ease-in-out"), kf(1280, 0, 0, -110, "ease-in-out")).
		k("mouth", kfs(0, 1.2, ""), kfs(180, 1.7, "ease-out"), kfs(360, 0.65, "ease-in-out"), kfs(560, 1.55, "ease-out"), kfs(860, 0.7, "ease-in-out"), kfs(1280, 1.2, "ease-in-out")))
}

func singOut() petpack.RigClip {
	return clip(420, false, 0, "", false, tr().
		k("root", kf(0, 0, -8, 0, ""), kf(420, 0, 0, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, 100, ""), kf(420, 0, 0, 0, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, -90, ""), kf(420, 0, 0, 0, "ease-in-out")).
		k("mouth", kfs(0, 1.2, ""), kfs(420, 0.85, "ease-in-out")).
		k("torso", kf(0, 0, 0, 6, ""), kf(420, 0, 0, 0, "ease-in-out")).
		k("head", kf(0, 0, 0, 4, ""), kf(420, 0, 0, 0, "ease-in-out")))
}

// march is a front-view step cycle: legs lift, arms swing, the window travels.
func march(ms int, lift, arm, bob float64) tracks {
	half := ms / 2
	quarter := ms / 4
	return tr().
		k("root", kf(0, 0, 0, 0, ""), kf(quarter, 0, -bob, 0, "ease-in-out"), kf(half, 0, 0, 0, "ease-in-out"), kf(half+quarter, 0, -bob*0.8, 0, "ease-in-out"), kf(ms, 0, 0, 0, "ease-in-out")).
		k("leg_l", kf(0, 0, 0, 0, ""), kf(quarter, 0, -lift, 12, "ease-out"), kf(half, 0, 2, 0, "ease-in-out"), kf(ms, 0, 0, 0, "ease-in-out")).
		k("leg_r", kf(0, 0, 2, 0, ""), kf(half, 0, 0, 0, "ease-in-out"), kf(half+quarter, 0, -lift, -12, "ease-out"), kf(ms, 0, 2, 0, "ease-in-out")).
		k("arm_l", kf(0, 0, 0, arm*0.4, ""), kf(half, 0, 0, -arm, "ease-in-out"), kf(ms, 0, 0, arm*0.4, "ease-in-out")).
		k("arm_r", kf(0, 0, 0, -arm*0.4, ""), kf(half, 0, 0, arm, "ease-in-out"), kf(ms, 0, 0, -arm*0.4, "ease-in-out")).
		k("torso", kf(0, 0, 0, -4, ""), kf(half, 0, 0, 5, "ease-in-out"), kf(ms, 0, 0, -4, "ease-in-out"))
}

func tailSway(ms int, amp float64) tracks {
	return tr().k("tail", kf(0, 0, 0, 0, ""), kf(ms/3, 0, 0, amp, "ease-in-out"), kf(ms*2/3, 0, 0, -amp*0.7, "ease-in-out"), kf(ms, 0, 0, 0, "ease-in-out"))
}

// secondaryMotion keeps the tail sway and adds a lagged braid swing.
// The tip uses a larger amplitude and an earlier phase, so its peak arrives
// after the upper bone. Linear samples keep the sine from being flattened.
// The two sides are half a turn apart, so they do not swing as one piece.
func secondaryMotion(ms int, tailAmp, hairAmp float64) tracks {
	const lag = 0.85
	const left = 0.4
	upper := hairAmp * 0.58
	right := left + math.Pi
	return tailSway(ms, tailAmp).
		k("braid_l", hairSwayKeys(ms, upper, left)...).
		k("braid_l_tip", hairSwayKeys(ms, hairAmp, left-lag)...).
		k("braid_r", hairSwayKeys(ms, upper, right)...).
		k("braid_r_tip", hairSwayKeys(ms, hairAmp, right-lag)...)
}

// liveMouse is the settled companion's breath. The slot stays hidden until
// that rearing stage, so earlier stages do not show the motion.
func liveMouse(base tracks, ms int) tracks {
	if ms < 2 {
		return base
	}
	half := ms / 2
	return base.k("mouse",
		kf(0, 0, 0, -8, ""),
		kf(half, 2, -5, 10, "ease-in-out"),
		kf(ms, 0, 0, -8, "ease-in-out"))
}

func hairSwayKeys(ms int, amp, phase float64) []petpack.RigKeyframe {
	const samples = 8
	frames := make([]petpack.RigKeyframe, 0, samples)
	prev := -1
	for i := 0; i < samples; i++ {
		at := ms * i / (samples - 1)
		if i == samples-1 {
			at = ms
		}
		if at <= prev {
			continue
		}
		rot := math.Round(amp*math.Sin(phase+2*math.Pi*float64(i)/float64(samples-1))*100) / 100
		ease := "linear"
		if len(frames) == 0 {
			ease = ""
		}
		frames = append(frames, kf(at, 0, 0, rot, ease))
		prev = at
	}
	if len(frames) >= 2 {
		frames[len(frames)-1].Rotate = frames[0].Rotate
		frames[len(frames)-1].AtMS = ms
	}
	return frames
}

// hangHair lets the plaits trail a head turn. Local rotation is the opposite
// of the head key, and the tip gives a little more, so the world tilt stays
// closer to vertical than the skull. Clips whose head barely moves are left
// alone. Click reactions do not play the secondary layer, so this is what
// keeps those nods from locking the braids to the face.
func hangHair(clips map[string]petpack.RigClip) {
	for _, c := range clips {
		head := c.Tracks["head"]
		if len(head) == 0 {
			continue
		}
		maxAbs := 0.0
		for _, key := range head {
			if a := math.Abs(key.Rotate); a > maxAbs {
				maxAbs = a
			}
		}
		if maxAbs < 6 {
			continue
		}
		c.Tracks["braid_l"] = hangKeys(head, -0.55)
		c.Tracks["braid_l_tip"] = hangKeys(head, -0.30)
		c.Tracks["braid_r"] = hangKeys(head, -0.55)
		c.Tracks["braid_r_tip"] = hangKeys(head, -0.30)
	}
}

func hangKeys(head []petpack.RigKeyframe, frac float64) []petpack.RigKeyframe {
	out := make([]petpack.RigKeyframe, len(head))
	for i, key := range head {
		out[i] = petpack.RigKeyframe{
			AtMS:   key.AtMS,
			Rotate: math.Round(frac*key.Rotate*100) / 100,
			Ease:   key.Ease,
		}
	}
	return out
}

func buildPerformer() *petpack.Performer {
	b := func(enter, loop, exit string, weight, minMS, maxMS, cool int, moods ...string) petpack.PerformerBehavior {
		return petpack.PerformerBehavior{Enter: enter, Loop: loop, Exit: exit, Weight: weight, MinMS: minMS, MaxMS: maxMS, CooldownMS: cool, Moods: moods}
	}
	bExpr := func(enter, loop, exit, expr string, weight, minMS, maxMS, cool int, moods ...string) petpack.PerformerBehavior {
		return petpack.PerformerBehavior{Enter: enter, Loop: loop, Exit: exit, Expression: expr, Weight: weight, MinMS: minMS, MaxMS: maxMS, CooldownMS: cool, Moods: moods}
	}
	ev := func(play, interrupt, mood, expr string, cool int) petpack.PerformerEvent {
		return petpack.PerformerEvent{Play: play, Interrupt: interrupt, Mood: mood, Expression: expr, CooldownMS: cool}
	}
	rc := func(event, play, interrupt, mood, expr string, cool, weight int) petpack.PerformerReaction {
		return petpack.PerformerReaction{Event: event, Play: play, Interrupt: interrupt, Mood: mood, Expression: expr, CooldownMS: cool, Weight: weight}
	}
	return &petpack.Performer{
		Version: 1,
		Moods:   []string{"calm", "curious", "focused", "pleased", "concerned", "tired", "excited", "affectionate", "sleepy", "playful", "proud", "shy"},
		Layers:  []string{"body", "expression", "gaze", "secondary"},
		Behaviors: map[string]petpack.PerformerBehavior{
			"idle_breathe":    b("idle_breathe_in", "idle_breathe_loop", "idle_breathe_out", 5, 3200, 6200, 4000, "calm", "tired"),
			"idle_look_left":  b("idle_look_left_in", "idle_look_left_loop", "idle_look_left_out", 3, 2400, 4200, 9000, "calm", "curious", "tired"),
			"idle_look_right": b("idle_look_right_in", "idle_look_right_loop", "idle_look_right_out", 3, 2400, 4200, 9000, "calm", "curious", "tired"),
			"idle_blink":      b("idle_blink_in", "idle_blink_loop", "idle_blink_out", 4, 900, 1800, 5000, "calm", "focused", "tired"),
			"idle_walk":       b("walk_in", "walk_loop", "walk_out", 3, 2200, 4800, 8000, "calm", "curious", "playful"),
			"idle_run":        bExpr("run_in", "run_loop", "run_out", "expr_playful", 1, 1600, 2800, 22000, "pleased", "calm", "excited", "playful"),
			"idle_jump":       bExpr("jump_in", "jump_loop", "jump_out", "expr_excited", 1, 1400, 2400, 18000, "pleased", "calm", "excited", "playful"),
			"idle_bend":       b("bend_in", "bend_loop", "bend_out", 1, 1800, 3200, 16000, "curious", "calm"),
			"idle_stretch":    bExpr("stretch_in", "stretch_loop", "stretch_out", "expr_sleepy", 2, 2000, 3600, 14000, "tired", "calm", "sleepy"),
			"idle_sing":       bExpr("sing_in", "sing_loop", "sing_out", "expr_pleased", 2, 2200, 4600, 12000, "pleased", "calm", "affectionate", "proud"),
			"idle_rest":       bExpr("rest_in", "rest_loop", "rest_out", "expr_sleepy", 1, 3000, 5600, 20000, "tired", "calm", "sleepy"),
			"idle_shift":      b("idle_shift_in", "idle_shift_loop", "idle_shift_out", 2, 2800, 5200, 12000, "calm", "tired"),
			"idle_drift":      b("idle_drift_in", "idle_drift_loop", "idle_drift_out", 2, 3200, 5600, 14000, "calm", "tired", "sleepy"),
			"idle_groom":      bExpr("idle_groom_in", "idle_groom_loop", "idle_groom_out", "expr_affectionate", 2, 2800, 4800, 16000, "calm", "tired", "affectionate"),
			"idle_attend":     b("idle_attend_in", "idle_attend_loop", "idle_attend_out", 2, 2500, 4600, 10000, "calm", "focused"),
			"idle_notice":     bExpr("idle_notice_in", "idle_notice_loop", "idle_notice_out", "expr_curious", 2, 2600, 4800, 11000, "calm", "curious"),
			"idle_twirl":      bExpr("idle_twirl_in", "idle_twirl_loop", "idle_twirl_out", "expr_playful", 2, 1800, 3200, 15000, "calm", "pleased", "playful", "excited"),
			"idle_nap":        bExpr("idle_nap_in", "idle_nap_loop", "idle_nap_out", "expr_sleepy", 1, 3200, 6000, 22000, "tired", "sleepy", "calm"),
			"idle_ear_twitch": bExpr("idle_ear_twitch_in", "idle_ear_twitch_loop", "idle_ear_twitch_out", "expr_curious", 2, 1600, 3000, 10000, "calm", "curious", "focused"),
		},
		States: map[string]petpack.PerformerState{
			"idle": {
				BehaviorPool: []string{"idle_breathe", "idle_look_left", "idle_look_right", "idle_blink", "idle_walk", "idle_run", "idle_jump", "idle_bend", "idle_stretch", "idle_sing", "idle_rest", "idle_shift", "idle_drift", "idle_groom", "idle_attend", "idle_notice", "idle_twirl", "idle_nap", "idle_ear_twitch"},
				Mood:         "calm", Expression: "expr_calm", Gaze: "gaze_wander", Secondary: "secondary_idle",
			},
			"listening": {Enter: "listen_in", Loop: "listen_loop", Exit: "listen_out", Mood: "curious", Expression: "expr_curious", Gaze: "gaze_left", Secondary: "secondary_listen"},
			"thinking":  {Enter: "think_in", Loop: "think_loop", Exit: "think_out", Mood: "focused", Expression: "expr_focus", Gaze: "gaze_up", Secondary: "secondary_think"},
			"speaking":  {Enter: "speak_in", Loop: "speak_loop", Exit: "speak_out", Mood: "pleased", Expression: "expr_speak", Gaze: "gaze_center", Secondary: "secondary_speak"},
			"done":      {Enter: "done_in", Loop: "done_loop", Exit: "done_out", Mood: "pleased", Expression: "expr_pleased", Gaze: "gaze_center", Secondary: "secondary_done"},
			"alert":     {Enter: "alert_in", Loop: "alert_loop", Exit: "alert_out", Mood: "concerned", Expression: "expr_concerned", Gaze: "gaze_right", Secondary: "secondary_alert"},
			"quiet":     {Enter: "quiet_in", Loop: "quiet_loop", Exit: "quiet_out", Mood: "tired", Expression: "expr_tired", Gaze: "gaze_center", Secondary: "secondary_quiet"},
		},
		Events: map[string]petpack.PerformerEvent{
			"click":          ev("react_click_greet", "soft", "pleased", "expr_affectionate", 2800),
			"hover":          ev("react_hover_peek", "soft", "curious", "expr_curious", 4000),
			"drag_start":     ev("react_drag_brace", "soft", "concerned", "expr_surprised", 800),
			"drag_end":       ev("react_drag_release", "soft", "calm", "expr_shy", 800),
			"task_started":   ev("react_task_focus", "soft", "focused", "expr_focus", 4000),
			"task_needs_you": ev("react_task_listen", "soft", "curious", "expr_curious", 4000),
			"task_done":      ev("react_task_celebrate", "soft", "pleased", "expr_excited", 6000),
			"task_failed":    ev("react_task_concern", "soft", "concerned", "expr_concerned", 6000),
			"long_idle":      ev("react_long_idle_rest", "after_loop", "tired", "expr_sleepy", 20000),
		},
		Reactions: map[string]petpack.PerformerReaction{
			"click_greet":    rc("click", "react_click_greet", "soft", "pleased", "expr_affectionate", 2800, 4),
			"click_notice":   rc("click", "react_click_notice", "soft", "curious", "expr_playful", 2800, 2),
			"hover_peek":     rc("hover", "react_hover_peek", "soft", "curious", "expr_curious", 4000, 3),
			"hover_blink":    rc("hover", "react_hover_blink", "soft", "calm", "expr_shy", 4500, 1),
			"drag_brace":     rc("drag_start", "react_drag_brace", "soft", "concerned", "expr_surprised", 800, 3),
			"drag_release":   rc("drag_end", "react_drag_release", "soft", "calm", "expr_shy", 800, 3),
			"task_focus":     rc("task_started", "react_task_focus", "soft", "focused", "expr_focus", 4000, 3),
			"task_listen":    rc("task_needs_you", "react_task_listen", "soft", "curious", "expr_curious", 4000, 3),
			"task_celebrate": rc("task_done", "react_task_celebrate", "soft", "pleased", "expr_excited", 6000, 3),
			// task_cheer keeps the reaction floor without offering a quieter finish.
			"task_cheer":     rc("task_done", "react_task_celebrate", "soft", "pleased", "expr_excited", 6000, 1),
			"task_concern":   rc("task_failed", "react_task_concern", "soft", "concerned", "expr_concerned", 6000, 3),
			"long_idle_rest": rc("long_idle", "react_long_idle_rest", "after_loop", "tired", "expr_sleepy", 20000, 3),
		},
		Rules: petpack.PerformerRules{NoRepeatLast: 3, CrossfadeMS: 160, MaxInterruptMS: 800},
	}
}

type tracks map[string][]petpack.RigKeyframe

func tr() tracks { return tracks{} }

func (t tracks) k(bone string, frames ...petpack.RigKeyframe) tracks {
	t[bone] = frames
	return t
}

func clip(ms int, loop bool, travel float64, cue string, soundLoop bool, t tracks) petpack.RigClip {
	return petpack.RigClip{DurationMS: ms, Loop: loop, TravelX: travel, Cue: cue, SoundLoop: soundLoop, Tracks: t}
}

func kf(at int, x, y, rot float64, ease string) petpack.RigKeyframe {
	return petpack.RigKeyframe{AtMS: at, X: x, Y: y, Rotate: rot, Ease: ease}
}

func kfs(at int, scaleY float64, ease string) petpack.RigKeyframe {
	return petpack.RigKeyframe{AtMS: at, ScaleY: scaleY, Ease: ease}
}

func sc(at int, sx, sy float64, ease string) petpack.RigKeyframe {
	return petpack.RigKeyframe{AtMS: at, ScaleX: sx, ScaleY: sy, Ease: ease}
}

func eye(at int, x, y, sx, sy float64, ease string) petpack.RigKeyframe {
	return petpack.RigKeyframe{AtMS: at, X: x, Y: y, ScaleX: sx, ScaleY: sy, Ease: ease}
}

func mouthKey(at int, y, scaleY float64, ease string) petpack.RigKeyframe {
	return petpack.RigKeyframe{AtMS: at, Y: y, ScaleY: scaleY, Ease: ease}
}

func texKey(at int, texture string, sx, sy float64, ease string) petpack.RigKeyframe {
	return petpack.RigKeyframe{AtMS: at, ScaleX: sx, ScaleY: sy, Texture: texture, Ease: ease}
}

func alphaKey(at int, alpha, sx, sy float64, ease string) petpack.RigKeyframe {
	a := alpha
	return petpack.RigKeyframe{AtMS: at, Alpha: &a, ScaleX: sx, ScaleY: sy, Ease: ease}
}

func fxKey(at int, texture string, x, y, sx, sy, alpha float64, ease string) petpack.RigKeyframe {
	a := alpha
	return petpack.RigKeyframe{AtMS: at, X: x, Y: y, ScaleX: sx, ScaleY: sy, Alpha: &a, Texture: texture, Ease: ease}
}

func writeAdornmentTextures(dir string) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		panic(err)
	}
	for _, part := range adornmentParts() {
		path := filepath.Join(dir, part.name)
		if err := writePNG(path, part.img); err != nil {
			panic(err)
		}
		fmt.Println("wrote", path)
	}
}

func adornmentParts() []struct {
	name string
	img  *image.NRGBA
} {
	return []struct {
		name string
		img  *image.NRGBA
	}{
		{"mouse-charm.png", drawMouseCharm()},
		{"slipper.png", drawSlipper()},
		{"mouse-pet.png", drawMousePet()},
	}
}

func drawMouseCharm() *image.NRGBA {
	const w, h = 36, 36
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	cx := float64(w) / 2
	cy := float64(h)/2 + 1
	fillEllipse(img, cx, cy+1, 12, 11, creamDeep)
	fillEllipse(img, cx, cy+2, 11, 9.5, cream)
	fillEllipse(img, cx-9, cy-8, 5, 6, point)
	fillEllipse(img, cx+9, cy-8, 5, 6, point)
	fillEllipse(img, cx-9, cy-7, 2.4, 3.2, earPink)
	fillEllipse(img, cx+9, cy-7, 2.4, 3.2, earPink)
	fillEllipse(img, cx, cy+4, 6, 4.5, muzzle)
	fillEllipse(img, cx-3.2, cy+0.5, 1.5, 1.7, iris)
	fillEllipse(img, cx+3.2, cy+0.5, 1.5, 1.7, iris)
	fillEllipse(img, cx-3.2, cy+0.6, 0.7, 0.8, pupil)
	fillEllipse(img, cx+3.2, cy+0.6, 0.7, 0.8, pupil)
	fillEllipse(img, cx, cy+3.4, 1.6, 1.15, nose)
	fillEllipse(img, cx, cy+10.5, 2.5, 2.3, bell)
	fillEllipse(img, cx, cy+10.8, 1.4, 1.2, bellDeep)
	fillEllipse(img, cx, cy+12.6, 0.55, 0.7, bellDeep)
	drawBow(img, cx, cy-13, 2.2)
	return img
}

func drawSlipper() *image.NRGBA {
	const w, h = 36, 18
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	// A dark sole sits on the painted shoe. The cuff and the toe bow are
	// what make the grown stage read as slippers rather than another shoe.
	fillEllipse(img, 20, 13.2, 14, 3.6, shoe)
	fillEllipse(img, 20, 11.2, 13.2, 4.8, dressDeep)
	fillEllipse(img, 21, 10.4, 12, 4, dress)
	fillEllipse(img, 25, 9.4, 5.6, 2.2, dressLite)
	fillEllipse(img, 9, 10, 5.2, 3.4, cream)
	fillEllipse(img, 9, 9.6, 3.8, 2.3, creamLite)
	drawBow(img, 24, 8.4, 1.7)
	return img
}

func drawMousePet() *image.NRGBA {
	const w, h = 48, 44
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	fillCapsule(img, 8, 30, 18, 24, 3.2, point)
	fillCapsule(img, 10, 29, 16, 24, 2.2, pointLite)
	fillEllipse(img, 24, 26, 13, 9, creamDeep)
	fillEllipse(img, 24, 26, 12, 8, cream)
	fillEllipse(img, 33, 18, 8.5, 7.2, cream)
	fillEllipse(img, 28, 10, 4.4, 5.2, point)
	fillEllipse(img, 37, 10, 4.4, 5.2, point)
	fillEllipse(img, 28, 11, 2, 2.4, earPink)
	fillEllipse(img, 37, 11, 2, 2.4, earPink)
	fillEllipse(img, 34.2, 15.4, 1.8, 2, iris)
	fillEllipse(img, 34.4, 15.6, 0.8, 0.9, pupil)
	fillEllipse(img, 35.2, 18.4, 1.5, 1.05, nose)
	fillCapsule(img, 30, 20, 22, 18, 0.55, pointLite)
	drawBow(img, 30, 13.5, 1.35)
	return img
}

func drawBow(img *image.NRGBA, cx, cy, scale float64) {
	fillEllipse(img, cx-scale*1.35, cy, scale*1.45, scale*0.95, bow)
	fillEllipse(img, cx+scale*1.35, cy, scale*1.45, scale*0.95, bow)
	fillEllipse(img, cx-scale*1.55, cy+scale*0.15, scale*0.7, scale*0.42, bowDeep)
	fillEllipse(img, cx+scale*1.55, cy+scale*0.15, scale*0.7, scale*0.42, bowDeep)
	fillEllipse(img, cx, cy, scale*0.55, scale*0.55, bowDeep)
	fillCapsule(img, cx-0.3, cy+scale*0.35, cx-scale*0.9, cy+scale*1.7, scale*0.28, bow)
	fillCapsule(img, cx+0.3, cy+scale*0.35, cx+scale*0.9, cy+scale*1.7, scale*0.28, bow)
}

func drawTextures(dir string) []string {
	parts := []struct {
		name string
		img  *image.NRGBA
	}{
		{"tail.png", drawTail()},
		{"leg-l.png", drawLeg(false)},
		{"leg-r.png", drawLeg(true)},
		{"torso.png", drawTorso()},
		{"arm-l.png", drawArm(false)},
		{"arm-r.png", drawArm(true)},
		{"ear-l.png", drawEar(false)},
		{"ear-r.png", drawEar(true)},
		{"head.png", drawHead()},
		{"braid.png", drawBraid(false)},
		{"braid-tip.png", drawBraid(true)},
		{"blush.png", drawBlush()},
		{"brow.png", drawBrow()},
		{"mouth.png", drawMouth()},
		{"mouth-open.png", drawMouthOpen()},
		{"mouth-cat.png", drawMouthCat()},
		{"eyes.png", drawEyes()},
		{"eyes-happy.png", drawEyesHappy()},
		{"eyes-star.png", drawEyesStar()},
		{"eyes-sleepy.png", drawEyesSleepy()},
		{"fx-empty.png", drawFXEmpty()},
		{"fx-heart.png", drawFXHeart()},
		{"fx-sparkle.png", drawFXSparkle()},
		{"fx-note.png", drawFXNote()},
		{"fx-zzz.png", drawFXZzz()},
		{"fx-question.png", drawFXQuestion()},
		{"fx-sweat.png", drawFXSweat()},
	}
	parts = append(parts, adornmentParts()...)
	rels := make([]string, 0, len(parts))
	for _, part := range parts {
		rel := "rig/" + part.name
		if err := writePNG(filepath.Join(dir, part.name), part.img); err != nil {
			panic(err)
		}
		rels = append(rels, rel)
	}
	return rels
}

func drawHead() *image.NRGBA {
	// Face center is the bitmap center, so the head turns around the face.
	// The seal-point cap and mask sit on the head. Ears, brows, blush, and
	// plaits are their own animated bones and are not baked into this texture.
	const w, h = 96, 112
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	cx := float64(w) / 2
	cy := float64(h) / 2
	// Cheek fluff and the point-colored cap. The muzzle stays cream.
	fillEllipse(img, cx-16, cy+14, 16, 14, creamDeep)
	fillEllipse(img, cx+16, cy+14, 16, 14, creamDeep)
	fillEllipse(img, cx-16, cy+13, 14, 12, cream)
	fillEllipse(img, cx+16, cy+13, 14, 12, cream)
	fillEllipse(img, cx, cy-10, 30, 26, pointDeep)
	fillEllipse(img, cx, cy-12, 28, 22, point)
	fillEllipse(img, cx-6, cy-24, 8, 4, pointLite)
	fillEllipse(img, cx, cy+4, 23, 25, creamDeep)
	fillEllipse(img, cx, cy+3, 21.5, 23.5, cream)
	fillEllipse(img, cx-1, cy-2, 10, 8, creamLite)
	// Hairline and the soft mask the eyes sit in.
	fillEllipse(img, cx, cy-16, 20, 8, point)
	fillEllipse(img, cx, cy-18, 12, 4, pointLite)
	fillEllipse(img, cx-14, cy-8, 8, 6, point)
	fillEllipse(img, cx+14, cy-8, 8, 6, point)
	mask := maskBrown
	mask.A = 70
	fillEllipse(img, cx-12, cy-2, 6, 3.2, mask)
	fillEllipse(img, cx+12, cy-2, 6, 3.2, mask)
	fillEllipse(img, cx, cy+12, 13, 9, muzzle)
	fillEllipse(img, cx, cy+8, 2.8, 2, nose)
	fillEllipse(img, cx-1.1, cy+8.7, 0.75, 0.5, noseDeep)
	fillEllipse(img, cx+1.1, cy+8.7, 0.75, 0.5, noseDeep)
	for i, dy := range []float64{-2.2, 0.6, 3.2} {
		yy := cy + 11 + dy
		fillEllipse(img, cx-8.5, yy, 0.7, 0.7, point)
		fillEllipse(img, cx+8.5, yy, 0.7, 0.7, point)
		spread := 0.6 * float64(i-1)
		fillCapsule(img, cx-9.2, yy, cx-30, yy-4+spread*3, 0.55, pointLite)
		fillCapsule(img, cx+9.2, yy, cx+30, yy-4+spread*3, 0.55, pointLite)
	}
	drawBow(img, cx+28, cy-30, 3.2)
	return img
}

func drawEar(right bool) *image.NRGBA {
	// Pivot is (0.5, 0.78) => (16, 34.32) anchored at the skull base (head ±24, -20).
	const w, h = 32, 44
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	cx := float64(w) / 2
	side := -1.0
	if right {
		side = 1.0
	}
	fillEllipse(img, cx, 22.3, 11, 16, pointDeep)
	fillEllipse(img, cx, 24.3, 8.5, 13, point)
	fillEllipse(img, cx, 26.3, 4.6, 8, earPink)
	fillEllipse(img, cx+side*1.2, 26.3, 2.2, 4, earDeep)
	fillEllipse(img, cx, 8.3, 3.2, 4.2, pointLite)
	return img
}

func drawBrow() *image.NRGBA {
	const w, h = 20, 10
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	fillCapsule(img, 4.5, 6.2, 10.2, 4.8, 1.35, brow)
	fillCapsule(img, 10.2, 4.8, 15.6, 5.4, 1.25, brow)
	return img
}

func drawBlush() *image.NRGBA {
	const w, h = 44, 14
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	cx, cy := float64(w)/2, float64(h)/2
	for _, side := range []float64{-1, 1} {
		bx := cx + side*12
		fillEllipse(img, bx, cy, 5.6, 2.9, blush)
		soft := blush
		soft.A = 75
		fillCapsule(img, bx-2.0, cy+0.8, bx-0.8, cy-0.9, 0.5, soft)
		fillCapsule(img, bx+0.6, cy+0.8, bx+1.8, cy-0.9, 0.5, soft)
	}
	return img
}

func drawBraid(tip bool) *image.NRGBA {
	// The joint is the bitmap center. One tapered lock hangs through the
	// lower half and overlaps its parent, so the two bones read as one plait
	// instead of a stack of separate tufts. Strands cross but stay inside
	// the lock, so the swing still reads as a single plait.
	w, h := 36, 84
	if tip {
		w, h = 32, 72
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	cx := float64(w) / 2
	joint := float64(h) / 2
	top := joint - 12
	bot := joint + 32
	r0, r1 := 8.4, 6.6
	if tip {
		bot = joint + 26
		r0, r1 = 6.8, 4.4
	}
	mid := (top + bot) / 2
	fillCapsule(img, cx, top, cx, bot, r0+1.2, pointDeep)
	fillCapsule(img, cx, top, cx, mid, r0, point)
	fillCapsule(img, cx, mid, cx+0.4, bot, r1, point)
	span := bot - top
	steps := 4
	if tip {
		steps = 3
	}
	for i := 0; i < steps; i++ {
		y := top + span*(float64(i)+0.35)/float64(steps)
		side := 2.4
		if i%2 == 1 {
			side = -2.4
		}
		fillEllipse(img, cx+side, y, r1*0.72, 3.4, point)
		fillEllipse(img, cx-side*0.4, y+2.2, r1*0.42, 2.2, pointLite)
	}
	// Highlight on local -x. The right slot mirrors it onto the outer edge.
	fillCapsule(img, cx-2.8, top+2, cx-2.2, bot-4, r1*0.32, pointLite)
	if tip {
		drawBow(img, cx, joint-6, 2.4)
		fillEllipse(img, cx, bot-1, 3.2, 3.6, pointLite)
	}
	return img
}

func drawEyes() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 56, 20))
	for _, x := range []float64{14, 42} {
		fillEllipse(img, x, 10.5, 9.2, 7.2, white)
		fillEllipse(img, x, 7.6, 9.2, 2.6, lash)
		fillEllipse(img, x, 11.2, 5.6, 5.8, irisDeep)
		fillEllipse(img, x, 11.2, 4.8, 5, iris)
		fillEllipse(img, x, 12.4, 3.2, 2.2, irisLite)
		fillEllipse(img, x, 11.3, 2.2, 2.6, pupil)
		fillEllipse(img, x-2.1, 8.8, 1.6, 1.7, white)
		fillEllipse(img, x+1.6, 12.2, 0.7, 0.7, white)
	}
	return img
}

func drawEyesHappy() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 56, 20))
	for _, x := range []float64{14, 42} {
		// Joyful curved crescent eyes (^ ^)
		fillCapsule(img, x-7.5, 13.0, x-3.2, 7.6, 2.1, lash)
		fillCapsule(img, x-3.2, 7.6, x+3.2, 7.6, 2.2, lash)
		fillCapsule(img, x+3.2, 7.6, x+7.5, 13.0, 2.1, lash)
		fillCapsule(img, x-5.8, 12.6, x, 8.8, 1.1, pointDeep)
		fillCapsule(img, x, 8.8, x+5.8, 12.6, 1.1, pointDeep)
	}
	return img
}

func drawEyesStar() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 56, 20))
	for _, x := range []float64{14, 42} {
		fillEllipse(img, x, 10.5, 9.4, 7.5, white)
		fillEllipse(img, x, 7.2, 9.4, 2.6, lash)
		fillEllipse(img, x, 11.0, 6.0, 6.2, irisDeep)
		fillEllipse(img, x, 11.0, 5.2, 5.4, iris)
		fillEllipse(img, x, 12.6, 3.6, 2.4, irisLite)
		// Sparkling 4-point star inside each eye.
		fillCapsule(img, x, 7.4, x, 14.6, 1.15, fxGold)
		fillCapsule(img, x-3.6, 11.0, x+3.6, 11.0, 1.15, fxGold)
		fillEllipse(img, x, 11.0, 1.8, 1.8, white)
		fillEllipse(img, x-2.8, 8.4, 1.5, 1.5, white)
		fillEllipse(img, x+2.4, 13.2, 0.9, 0.9, white)
	}
	return img
}

func drawEyesSleepy() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 56, 20))
	for _, x := range []float64{14, 42} {
		fillEllipse(img, x, 12.0, 8.8, 4.4, white)
		fillEllipse(img, x, 12.4, 5.0, 3.6, irisDeep)
		fillEllipse(img, x, 12.6, 4.2, 3.0, iris)
		fillEllipse(img, x, 13.2, 2.0, 1.6, pupil)
		fillEllipse(img, x-1.8, 11.6, 1.1, 1.0, white)
		// Heavy drooping upper lid.
		fillEllipse(img, x, 9.0, 9.2, 3.0, creamDeep)
		fillCapsule(img, x-8.2, 10.6, x+8.2, 11.2, 1.9, lash)
	}
	return img
}

func drawMouth() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 28, 16))
	fillCapsule(img, 7, 6, 14, 10, 1.7, lip)
	fillCapsule(img, 21, 6, 14, 10, 1.7, lip)
	fillCapsule(img, 8.2, 6.6, 14, 9.2, 0.9, lipDeep)
	fillCapsule(img, 19.8, 6.6, 14, 9.2, 0.9, lipDeep)
	fillEllipse(img, 14, 10.4, 1.6, 1.1, lipDeep)
	return img
}

func drawMouthOpen() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 28, 16))
	fillEllipse(img, 14, 8.8, 6.8, 5.4, lipDeep)
	fillEllipse(img, 14, 8.8, 5.4, 4.2, fxHeartDeep)
	fillEllipse(img, 14, 11.0, 3.8, 2.4, earPink)
	fillCapsule(img, 7.6, 5.2, 20.4, 5.2, 1.4, lip)
	return img
}

func drawMouthCat() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 28, 16))
	// Playful :3 cat smile
	fillCapsule(img, 6.4, 7.4, 10.2, 10.6, 1.5, lipDeep)
	fillCapsule(img, 10.2, 10.6, 14.0, 7.6, 1.5, lipDeep)
	fillCapsule(img, 14.0, 7.6, 17.8, 10.6, 1.5, lipDeep)
	fillCapsule(img, 17.8, 10.6, 21.6, 7.4, 1.5, lipDeep)
	fillEllipse(img, 14.0, 7.4, 1.3, 1.1, lip)
	return img
}

func drawFXEmpty() *image.NRGBA {
	return image.NewNRGBA(image.Rect(0, 0, 2, 2))
}

func drawFXHeart() *image.NRGBA {
	const w, h = 32, 32
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	fillEllipse(img, 11.4, 12.2, 6.6, 6.4, fxHeartDeep)
	fillEllipse(img, 20.6, 12.2, 6.6, 6.4, fxHeartDeep)
	fillCapsule(img, 7.2, 15.2, 16.0, 25.4, 4.2, fxHeartDeep)
	fillCapsule(img, 24.8, 15.2, 16.0, 25.4, 4.2, fxHeartDeep)
	fillEllipse(img, 11.6, 12.0, 5.2, 5.0, fxHeart)
	fillEllipse(img, 20.4, 12.0, 5.2, 5.0, fxHeart)
	fillCapsule(img, 8.6, 14.8, 16.0, 23.4, 3.2, fxHeart)
	fillCapsule(img, 23.4, 14.8, 16.0, 23.4, 3.2, fxHeart)
	fillEllipse(img, 10.2, 10.4, 2.0, 1.6, white)
	return img
}

func drawFXSparkle() *image.NRGBA {
	const w, h = 32, 32
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	// Main 4-point star
	fillCapsule(img, 16, 4, 16, 28, 2.4, fxGold)
	fillCapsule(img, 4, 16, 28, 16, 2.4, fxGold)
	fillEllipse(img, 16, 16, 5.2, 5.2, fxGold)
	fillCapsule(img, 16, 6.5, 16, 25.5, 1.2, white)
	fillCapsule(img, 6.5, 16, 25.5, 16, 1.2, white)
	fillEllipse(img, 16, 16, 2.8, 2.8, white)
	// Mini side twinkle
	fillCapsule(img, 26, 5, 26, 11, 0.9, fxGoldLite)
	fillCapsule(img, 23, 8, 29, 8, 0.9, fxGoldLite)
	return img
}

func drawFXNote() *image.NRGBA {
	const w, h = 32, 32
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	fillCapsule(img, 12, 22, 12, 8, 1.8, dressDeep)
	fillCapsule(img, 24, 19, 24, 6, 1.8, dressDeep)
	fillCapsule(img, 12, 8, 24, 6, 2.4, dress)
	fillEllipse(img, 9.6, 23.0, 4.4, 3.2, dressDeep)
	fillEllipse(img, 9.6, 22.6, 3.2, 2.2, dressLite)
	fillEllipse(img, 21.6, 20.0, 4.4, 3.2, dressDeep)
	fillEllipse(img, 21.6, 19.6, 3.2, 2.2, dressLite)
	return img
}

func drawFXZzz() *image.NRGBA {
	const w, h = 32, 32
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	// Large Z (upper right)
	fillCapsule(img, 14, 7, 26, 7, 1.8, fxBlue)
	fillCapsule(img, 26, 7, 14, 18, 1.8, fxBlue)
	fillCapsule(img, 14, 18, 26, 18, 1.8, fxBlue)
	// Small z (lower left)
	fillCapsule(img, 5, 20, 12, 20, 1.4, fxBlueLite)
	fillCapsule(img, 12, 20, 5, 27, 1.4, fxBlueLite)
	fillCapsule(img, 5, 27, 12, 27, 1.4, fxBlueLite)
	return img
}

func drawFXQuestion() *image.NRGBA {
	const w, h = 32, 32
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	fillCapsule(img, 11, 10, 15, 6.5, 2.3, bellDeep)
	fillCapsule(img, 15, 6.5, 20.5, 8.5, 2.3, bellDeep)
	fillCapsule(img, 20.5, 8.5, 19.5, 13.5, 2.3, bellDeep)
	fillCapsule(img, 19.5, 13.5, 15.5, 16.8, 2.3, bellDeep)
	fillCapsule(img, 15.5, 16.8, 15.5, 19.8, 2.3, bellDeep)
	fillCapsule(img, 11.4, 9.8, 15.2, 7.0, 1.4, fxGold)
	fillCapsule(img, 15.2, 7.0, 19.8, 8.8, 1.4, fxGold)
	fillCapsule(img, 19.8, 8.8, 19.0, 13.2, 1.4, fxGold)
	fillCapsule(img, 19.0, 13.2, 15.5, 16.6, 1.4, fxGold)
	fillCapsule(img, 15.5, 16.6, 15.5, 19.4, 1.4, fxGold)
	fillEllipse(img, 15.5, 25.0, 2.7, 2.7, bellDeep)
	fillEllipse(img, 15.5, 24.8, 1.8, 1.8, fxGold)
	return img
}

func drawFXSweat() *image.NRGBA {
	const w, h = 32, 32
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	fillCapsule(img, 16, 6.5, 11.2, 20.0, 2.4, fxBlue)
	fillCapsule(img, 16, 6.5, 20.8, 20.0, 2.4, fxBlue)
	fillEllipse(img, 16, 20.6, 6.4, 6.8, fxBlue)
	fillCapsule(img, 16, 9.0, 12.6, 19.6, 1.8, fxCyan)
	fillCapsule(img, 16, 9.0, 19.4, 19.6, 1.8, fxCyan)
	fillEllipse(img, 16, 20.6, 5.0, 5.4, fxCyan)
	fillEllipse(img, 13.8, 19.0, 1.6, 2.4, white)
	return img
}

func drawTorso() *image.NRGBA {
	// Waist is the bitmap center. Neck and shoulders sit above it, the skirt below.
	const w, h = 100, 124
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	cx := float64(w) / 2
	waist := float64(h) / 2
	fillCapsule(img, cx, waist-40, cx, waist-24, 8, creamDeep)
	fillCapsule(img, cx, waist-40, cx, waist-24, 6.6, cream)
	// The ruff is the long fur around a ragdoll's neck.
	fillEllipse(img, cx, waist-22, 24, 11, creamDeep)
	fillEllipse(img, cx-16, waist-20, 10, 7, cream)
	fillEllipse(img, cx+16, waist-20, 10, 7, cream)
	fillEllipse(img, cx, waist-20, 18, 8, cream)
	fillEllipse(img, cx, waist-16, 9, 5, muzzle)
	fillEllipse(img, cx, waist-8, 17, 13, dressDeep)
	fillEllipse(img, cx, waist-8, 15, 11.5, dress)
	fillEllipse(img, cx, waist-8, 6.5, 8, dressLite)
	fillEllipse(img, cx, waist-16, 9, 2.6, white)
	drawBow(img, cx, waist-6, 2.6)
	fillCapsule(img, cx-12, waist+4, cx-26, waist+46, 9, dressDeep)
	fillCapsule(img, cx+12, waist+4, cx+26, waist+46, 9, dressDeep)
	fillEllipse(img, cx, waist+24, 26, 20, dressDeep)
	fillEllipse(img, cx, waist+22, 23, 17, dress)
	fillEllipse(img, cx, waist+18, 8, 12, dressLite)
	fillEllipse(img, cx, waist+42, 28, 6, dressLite)
	fillEllipse(img, cx, waist+46, 26, 3.2, dressDeep)
	return img
}

func drawArm(right bool) *image.NRGBA {
	// Shoulder joint is the bitmap center. The limb hangs in the lower half.
	// Fur is cream; the paw is the dark point, with toes and a pad.
	const w, h = 28, 168
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	cx := float64(w) / 2
	joint := float64(h) / 2
	fillEllipse(img, cx, joint, 8, 7, creamDeep)
	fillEllipse(img, cx, joint, 6.6, 5.6, cream)
	fillCapsule(img, cx, joint+2, cx, joint+32, 6.4, creamDeep)
	fillCapsule(img, cx, joint+2, cx-0.6, joint+32, 5.2, cream)
	fillCapsule(img, cx-1.6, joint+6, cx-1.2, joint+28, 1.4, creamLite)
	fillEllipse(img, cx, joint+32, 5, 4, creamDeep)
	fillCapsule(img, cx, joint+32, cx+0.6, joint+58, 5.4, creamDeep)
	fillCapsule(img, cx, joint+32, cx+0.4, joint+56, 4.3, cream)
	fillEllipse(img, cx+0.6, joint+64, 7.2, 8, pointDeep)
	fillEllipse(img, cx+0.6, joint+63, 6.2, 7, point)
	fillEllipse(img, cx-2.2, joint+60, 2.1, 2.4, pointLite)
	fillEllipse(img, cx+0.4, joint+59, 2.1, 2.4, pointLite)
	fillEllipse(img, cx+3, joint+60.5, 2.1, 2.4, pointLite)
	fillEllipse(img, cx+0.8, joint+68, 2.4, 1.8, pad)
	if right {
		return mirrorNRGBA(img)
	}
	return img
}

func drawLeg(right bool) *image.NRGBA {
	const w, h = 28, 136
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	cx := float64(w) / 2
	joint := float64(h) / 2
	fillCapsule(img, cx, joint+2, cx, joint+26, 7.2, creamDeep)
	fillCapsule(img, cx, joint+2, cx-0.5, joint+26, 6, cream)
	fillEllipse(img, cx, joint+26, 5.4, 4.2, creamDeep)
	fillCapsule(img, cx, joint+26, cx, joint+46, 5.2, creamDeep)
	fillCapsule(img, cx, joint+26, cx-0.4, joint+44, 4.2, cream)
	fillEllipse(img, cx, joint+46, 6.2, 5, point)
	fillEllipse(img, cx+1, joint+54, 8.4, 4, shoe)
	fillEllipse(img, cx+2, joint+52, 6, 2.4, shoeLite)
	fillCapsule(img, cx-2, joint+50, cx+4, joint+50, 0.7, shoeLite)
	if right {
		return mirrorNRGBA(img)
	}
	return img
}

func drawTail() *image.NRGBA {
	// The joint is the bitmap center. The plume grows to the right:
	// cream at the base, seal brown along the length, darker at the tip.
	const w, h = 128, 48
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	cx, cy := float64(w)/2, float64(h)/2
	fillCapsule(img, cx-4, cy+2, cx+22, cy+2, 7.5, creamDeep)
	fillCapsule(img, cx-2, cy+1, cx+20, cy+1, 6, cream)
	fillCapsule(img, cx+16, cy+1, cx+40, cy-4, 9, pointDeep)
	fillCapsule(img, cx+18, cy, cx+38, cy-5, 7.2, point)
	fillEllipse(img, cx+48, cy-8, 12, 11, pointDeep)
	fillEllipse(img, cx+48, cy-9, 9.5, 8.5, point)
	fillEllipse(img, cx+46, cy-12, 4, 3, pointLite)
	fillCapsule(img, cx+8, cy-1, cx+24, cy-2, 1.6, creamLite)
	return img
}

var (
	cream       = color.NRGBA{255, 236, 214, 255}
	creamDeep   = color.NRGBA{228, 196, 168, 255}
	creamLite   = color.NRGBA{255, 248, 240, 255}
	point       = color.NRGBA{122, 84, 68, 255}
	pointDeep   = color.NRGBA{78, 52, 44, 255}
	pointLite   = color.NRGBA{176, 132, 108, 255}
	maskBrown   = color.NRGBA{146, 104, 86, 255}
	muzzle      = color.NRGBA{255, 250, 246, 255}
	earDeep     = color.NRGBA{214, 140, 150, 255}
	earPink     = color.NRGBA{244, 186, 186, 255}
	nose        = color.NRGBA{232, 140, 150, 255}
	noseDeep    = color.NRGBA{176, 84, 102, 255}
	brow        = color.NRGBA{78, 52, 44, 255}
	blush       = color.NRGBA{240, 150, 150, 110}
	bow         = color.NRGBA{214, 84, 122, 255}
	bowDeep     = color.NRGBA{168, 52, 88, 255}
	bell        = color.NRGBA{232, 184, 74, 255}
	bellDeep    = color.NRGBA{168, 116, 32, 255}
	dress       = color.NRGBA{214, 96, 132, 255}
	dressLite   = color.NRGBA{244, 168, 190, 255}
	dressDeep   = color.NRGBA{168, 64, 102, 255}
	white       = color.NRGBA{255, 250, 246, 255}
	iris        = color.NRGBA{46, 118, 214, 255}
	irisDeep    = color.NRGBA{24, 72, 156, 255}
	irisLite    = color.NRGBA{150, 196, 236, 255}
	pupil       = color.NRGBA{16, 28, 48, 255}
	lash        = color.NRGBA{48, 32, 28, 255}
	lip         = color.NRGBA{196, 96, 112, 255}
	lipDeep     = color.NRGBA{160, 64, 84, 255}
	pad         = color.NRGBA{232, 150, 160, 255}
	shoe        = color.NRGBA{62, 44, 40, 255}
	shoeLite    = color.NRGBA{120, 86, 74, 255}
	fxHeart     = color.NRGBA{252, 108, 146, 255}
	fxHeartDeep = color.NRGBA{210, 62, 106, 255}
	fxGold      = color.NRGBA{252, 206, 76, 255}
	fxGoldLite  = color.NRGBA{255, 236, 156, 255}
	fxBlue      = color.NRGBA{96, 156, 232, 255}
	fxBlueLite  = color.NRGBA{160, 202, 248, 255}
	fxCyan      = color.NRGBA{126, 212, 246, 255}
)

func fillCapsule(img *image.NRGBA, x1, y1, x2, y2, r float64, c color.NRGBA) {
	if r < 0.5 || c.A == 0 {
		return
	}
	minX := int(math.Min(x1, x2) - r - 1)
	maxX := int(math.Max(x1, x2) + r + 1)
	minY := int(math.Min(y1, y2) - r - 1)
	maxY := int(math.Max(y1, y2) + r + 1)
	b := img.Bounds()
	if minX < b.Min.X {
		minX = b.Min.X
	}
	if minY < b.Min.Y {
		minY = b.Min.Y
	}
	if maxX > b.Max.X-1 {
		maxX = b.Max.X - 1
	}
	if maxY > b.Max.Y-1 {
		maxY = b.Max.Y - 1
	}
	dx, dy := x2-x1, y2-y1
	l2 := dx*dx + dy*dy
	for y := minY; y <= maxY; y++ {
		for x := minX; x <= maxX; x++ {
			px := float64(x) + 0.5
			py := float64(y) + 0.5
			t := 0.0
			if l2 > 0 {
				t = ((px-x1)*dx + (py-y1)*dy) / l2
				if t < 0 {
					t = 0
				} else if t > 1 {
					t = 1
				}
			}
			qx, qy := x1+t*dx, y1+t*dy
			dist := math.Hypot(px-qx, py-qy)
			if dist >= r+0.8 {
				continue
			}
			cover := 1.0
			if dist > r-0.8 {
				cover = (r + 0.8 - dist) / 1.6
			}
			src := c
			src.A = uint8(float64(c.A) * cover)
			blend(img, x, y, src)
		}
	}
}

func fillEllipse(img *image.NRGBA, cx, cy, rx, ry float64, c color.NRGBA) {
	if rx < 0.5 || ry < 0.5 || c.A == 0 {
		return
	}
	minX := int(cx - rx - 1)
	maxX := int(cx + rx + 1)
	minY := int(cy - ry - 1)
	maxY := int(cy + ry + 1)
	b := img.Bounds()
	if minX < b.Min.X {
		minX = b.Min.X
	}
	if minY < b.Min.Y {
		minY = b.Min.Y
	}
	if maxX > b.Max.X-1 {
		maxX = b.Max.X - 1
	}
	if maxY > b.Max.Y-1 {
		maxY = b.Max.Y - 1
	}
	for y := minY; y <= maxY; y++ {
		for x := minX; x <= maxX; x++ {
			dx := (float64(x) + 0.5 - cx) / rx
			dy := (float64(y) + 0.5 - cy) / ry
			d := dx*dx + dy*dy
			if d >= 1.08 {
				continue
			}
			cover := 1.0
			if d > 0.86 {
				cover = (1.08 - d) / 0.22
			}
			src := c
			src.A = uint8(float64(c.A) * cover)
			blend(img, x, y, src)
		}
	}
}

func blend(img *image.NRGBA, x, y int, src color.NRGBA) {
	if src.A == 0 {
		return
	}
	i := img.PixOffset(x, y)
	dstA := uint32(img.Pix[i+3])
	srcA := uint32(src.A)
	outA := srcA + dstA*(255-srcA)/255
	if outA == 0 {
		return
	}
	img.Pix[i] = uint8((uint32(src.R)*srcA + uint32(img.Pix[i])*dstA*(255-srcA)/255) / outA)
	img.Pix[i+1] = uint8((uint32(src.G)*srcA + uint32(img.Pix[i+1])*dstA*(255-srcA)/255) / outA)
	img.Pix[i+2] = uint8((uint32(src.B)*srcA + uint32(img.Pix[i+2])*dstA*(255-srcA)/255) / outA)
	img.Pix[i+3] = uint8(outA)
}

func mirrorNRGBA(src *image.NRGBA) *image.NRGBA {
	b := src.Bounds()
	dst := image.NewNRGBA(b)
	w := b.Dx()
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < w; x++ {
			si := src.PixOffset(b.Min.X+x, b.Min.Y+y)
			di := dst.PixOffset(b.Min.X+w-1-x, b.Min.Y+y)
			copy(dst.Pix[di:di+4], src.Pix[si:si+4])
		}
	}
	return dst
}

func writePNG(path string, img image.Image) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

func opaqueTop(img *image.NRGBA) int {
	if img == nil {
		return 1 << 30
	}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if img.Pix[img.PixOffset(x, y)+3] > 24 {
				return y
			}
		}
	}
	return b.Max.Y
}

func centroidX(img *image.NRGBA) float64 {
	if img == nil {
		return 0
	}
	b := img.Bounds()
	var sum float64
	var n int
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if img.Pix[img.PixOffset(x, y)+3] > 24 {
				sum += float64(x)
				n++
			}
		}
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}
