package desktopbot

import "testing"

func TestStripCommandTextRemovesTheWholeCommandRun(t *testing.T) {
	in := "检查 macmini 上的硬负样本重训实验：ssh -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -i ~/.ssh/id_ed25519 -p 99 znsoft@home.rapidai.tech 'cd ~/harmful-clf; python train_hn.py'"
	got := StripCommandText(in)
	if got != "检查 macmini 上的硬负样本重训实验" {
		t.Fatalf("got %q", got)
	}
	if HasCommandText(got) {
		t.Fatalf("command survived: %q", got)
	}
}

func TestStripCommandTextKeepsProse(t *testing.T) {
	in := "我看了下训练，三个子任务跑完了，指标还没出来"
	if got := StripCommandText(in); got != in {
		t.Fatalf("got %q", got)
	}
	in = "metrics_model_hn.json 还没生成"
	if got := StripCommandText(in); got != in {
		t.Fatalf("got %q", got)
	}
}

func TestStripCommandTextKeepsAFileName(t *testing.T) {
	// A file name is not a command: it is part of what the check looked at.
	in := "跑完了 train_hn.py，还在等指标"
	got := StripCommandText(in)
	if got != in {
		t.Fatalf("got %q", got)
	}
}

func TestStripCommandTextDropsACommandOnlyLine(t *testing.T) {
	if got := StripCommandText("ssh -p 99 znsoft@home.rapidai.tech 'cd ~/x'"); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestStripCommandTextRemovesSecretsOutsideACommand(t *testing.T) {
	got := StripCommandText("密钥 ~/.ssh/id_ed25519 我用它连的机器")
	if got != "密钥 我用它连的机器" {
		t.Fatalf("got %q", got)
	}
}
