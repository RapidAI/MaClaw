package guiapp

import (
	"errors"
	"fmt"
	"strings"
)

// 改一件活的信息：先算清楚这一次到底要改什么，再一件一件改。
//
// 拆成「算」和「改」两半，为的是两件事：
//
//   - 读回来的是真的：弹窗里显示的那几栏就是这件活现在的样子 —— 模型绑定、
//     远端目标都从既有后端能力里读（GetTaskLLMChoice / GetRemoteCodingTaskMeta），
//     不是猜的，也不是空着。
//   - 改了就是改了：模型那对（服务商 + 模型）和远端目标那组（主机 + 用户 +
//     端口 + 远程目录）都是**一起生效**的东西。半对半错要么被后端当成
//     「清掉」（SetTaskLLMChoice 空的那半就是清空这个任务钉的模型），要么
//     钉出一个不搭的组合。所以这两组要么整组给齐，要么不给。
//
// 空的字段＝不改那一项：用户没碰的字段不许被写空。

// bubaoTaskState 是一件活现在的样子。
type bubaoTaskState struct {
	// Name 是显示名。
	Name string
	// Description 是用户当初交待的那句（观察名单里的那把尺子）。
	Description string
	// WorkingDir 是这件活跑在哪。
	WorkingDir string
	// Provider 与 Model 是这件活现在用的模型。
	// 没单独钉就是跟着全局模型分配走（FollowsAssignment）。
	Provider string
	Model    string
	// SSHHost / SSHUser / SSHPort / SSHWorkDir 是远端目标。
	// 本地任务没有远端目标，这时整组是空的。
	SSHHost    string
	SSHUser    string
	SSHPort    int
	SSHWorkDir string
}

// bubaoTaskEditPlan 这一次到底要改什么（空字段＝不改那一项）。
type bubaoTaskEditChanges struct {
	// Rename 是新名字（空＝不改）。
	Rename string
	// Description 是新说明（空＝不改）。
	Description string
	// WorkingDir 是新工作目录（空＝不改）。
	WorkingDir string
	// Provider 与 Model 是新模型（一对，要么都有要么都没有）。
	Provider string
	Model    string
	// SSHHost / SSHUser / SSHPort / SSHWorkDir 是新远端目标（一组）。
	SSHHost    string
	SSHUser    string
	SSHPort    int
	SSHWorkDir string
}

// Empty 报告这次有没有要改的东西。
func (p bubaoTaskEditChanges) Empty() bool {
	return p.Rename == "" &&
		p.Description == "" &&
		p.WorkingDir == "" &&
		p.Provider == "" &&
		p.Model == "" &&
		p.SSHHost == "" &&
		p.SSHUser == "" &&
		p.SSHPort == 0 &&
		p.SSHWorkDir == ""
}

// bubaoTaskEditPlan 算出这一次到底要改什么。
//
// 请求里没送的那一半，从现状补齐 —— 补齐不了就说清楚补不齐，不猜：
//
//   - 模型那对**不补**：模型得配得上它的服务商，补一半等于钉一个不搭的
//     组合。只给了一头就说清楚还差一个。
//   - 远端目标那组**补**：主机、用户名、远程目录、端口是各自独立的，补齐
//     不会把两样东西配错 —— 只改端口就只送端口，缺的从现状拿。
func bubaoTaskEditPlan(req BubaoDataWriteRequest, cur bubaoTaskState) (bubaoTaskEditChanges, error) {
	plan := bubaoTaskEditChanges{}
	if name := strings.TrimSpace(req.Name); name != "" {
		plan.Rename = name
	}
	if desc := strings.TrimSpace(req.Description); desc != "" {
		plan.Description = desc
	}
	if dir := strings.TrimSpace(req.WorkingDir); dir != "" {
		plan.WorkingDir = dir
	}
	provider := strings.TrimSpace(req.Provider)
	model := strings.TrimSpace(req.Model)
	if provider != "" || model != "" {
		if provider == "" || model == "" {
			return bubaoTaskEditChanges{}, fmt.Errorf("服务商和模型要一起改：还差一个")
		}
		plan.Provider = provider
		plan.Model = model
	}
	host := strings.TrimSpace(req.SSHHost)
	user := strings.TrimSpace(req.SSHUser)
	workDir := strings.TrimSpace(req.SSHWorkDir)
	port := req.SSHPort
	if host != "" || user != "" || workDir != "" || port > 0 {
		if host == "" {
			host = strings.TrimSpace(cur.SSHHost)
		}
		if user == "" {
			user = strings.TrimSpace(cur.SSHUser)
		}
		if workDir == "" {
			workDir = strings.TrimSpace(cur.SSHWorkDir)
		}
		if port <= 0 {
			port = cur.SSHPort
		}
		if port <= 0 {
			port = 22
		}
		if host == "" || user == "" || workDir == "" {
			return bubaoTaskEditChanges{}, fmt.Errorf("改远端目标要连主机、用户名和远程目录一起改")
		}
		// 和现在一模一样就别改：用户把某一栏清空，说的多半是「那一栏别动」，
		// 不是「把它删掉」。远端目标删掉不是这个面做的事。
		if host == strings.TrimSpace(cur.SSHHost) &&
			user == strings.TrimSpace(cur.SSHUser) &&
			workDir == strings.TrimSpace(cur.SSHWorkDir) &&
			port == cur.SSHPort {
			return plan, nil
		}
		plan.SSHHost = host
		plan.SSHUser = user
		plan.SSHPort = port
		plan.SSHWorkDir = workDir
	}
	return plan, nil
}

// bubaoDataTaskState 读一件活现在的样子。
//
// row 是这条任务在索引里的那一条（找不到就是空的那条）。
func (a *App) bubaoDataTaskState(path string, row ProjectSearchResult) bubaoTaskState {
	state := bubaoTaskState{
		Name:        row.Name,
		WorkingDir:  row.WorkingDir,
		Description: bubaoWatchGoalFor(path),
	}
	// 模型绑定：既有后端能力，读得到就是真的读到了。
	if choice, err := a.GetTaskLLMChoice(path); err == nil {
		state.Provider = strings.TrimSpace(choice.ProviderID)
		state.Model = strings.TrimSpace(choice.Model)
	}
	// 远端目标：本地任务没有，这时整组留空（不摆一个假的端口出来）。
	if meta, err := a.GetRemoteCodingTaskMeta(path); err == nil && strings.TrimSpace(meta.Host) != "" {
		state.SSHHost = strings.TrimSpace(meta.Host)
		state.SSHUser = strings.TrimSpace(meta.User)
		state.SSHPort = meta.Port
		state.SSHWorkDir = strings.TrimSpace(meta.WorkDir)
	}
	return state
}

// bubaoDataCurrentTaskState 读一件活现在的样子（自己去找那一条记录）。
func (a *App) bubaoDataCurrentTaskState(path string) bubaoTaskState {
	row := ProjectSearchResult{}
	if rows := a.ListTasks(500); len(rows) > 0 {
		for _, item := range rows {
			if normalizeProjectSessionPath(item.ProjectPath) == path {
				row = item
				break
			}
		}
	}
	return a.bubaoDataTaskState(path, row)
}

// bubaoDataApplyTaskEdit 改这件活的信息：名字、说明、工作目录、模型、远端目标。
//
// 每一项都落到既有后端能力上（RenameTask / writeTaskWorkingDir /
// SetTaskLLMChoice / UpdateRemoteCodingTaskMeta），布宝和用户在侧边栏改的
// 是同一件事，走的是同一段代码。
//
// 改到一半没改成，要说清楚已经改好了哪几项 —— 不能一句「没改成」把已经
// 改掉的事也一起吞了。
func (a *App) bubaoDataApplyTaskEdit(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	path := normalizeProjectSessionPath(req.ID)
	if path == "" {
		return BubaoDataWriteResult{}, errors.New("没有找到这个任务")
	}
	plan, err := bubaoTaskEditPlan(req, a.bubaoDataCurrentTaskState(path))
	if err != nil {
		return BubaoDataWriteResult{}, err
	}
	if plan.Empty() {
		return BubaoDataWriteResult{}, errors.New("没有要改的内容")
	}
	changed := map[string]interface{}{}
	messages := make([]string, 0, 5)

	// 说明改的是**观察名单里的那把尺子**（用户当初交待的那句，结果好坏拿
	// 它量）。尺子改不了就是没改成：这件活不在布宝的观察名单里（不是布宝
	// 交待出去的），没有尺子可改。这种话要说出来 —— 说成「说明改好了」，
	// 用户会以为下次汇报还拿这句当尺子。
	if plan.Description != "" {
		if !bubaoWatchGoalSet(path, plan.Description) {
			return BubaoDataWriteResult{}, errors.New("这件活不在布宝的观察名单里，说明没有改到")
		}
		changed["description"] = plan.Description
		messages = append(messages, "说明改好了")
	}
	if plan.Rename != "" {
		name := a.RenameTask(path, plan.Rename)
		if name == "" {
			return BubaoDataWriteResult{}, bubaoTaskEditFailure("名字", errors.New("改名没有改成"), messages)
		}
		changed["name"] = name
		messages = append(messages, "名字改好了")
	}
	if plan.WorkingDir != "" {
		if err := a.writeTaskWorkingDir(path, plan.WorkingDir); err != nil {
			return BubaoDataWriteResult{}, bubaoTaskEditFailure("工作目录", err, messages)
		}
		changed["working_dir"] = plan.WorkingDir
		messages = append(messages, "工作目录改好了")
	}
	if plan.Provider != "" {
		if err := a.SetTaskLLMChoice(path, plan.Provider, plan.Model); err != nil {
			return BubaoDataWriteResult{}, bubaoTaskEditFailure("模型", err, messages)
		}
		changed["provider"] = plan.Provider
		changed["model"] = plan.Model
		messages = append(messages, "模型改好了")
	}
	if plan.SSHHost != "" {
		if err := a.UpdateRemoteCodingTaskMeta(path, plan.SSHHost, plan.SSHUser, plan.SSHWorkDir, plan.SSHPort); err != nil {
			return BubaoDataWriteResult{}, bubaoTaskEditFailure("远端目标", err, messages)
		}
		changed["ssh_host"] = plan.SSHHost
		changed["ssh_user"] = plan.SSHUser
		changed["ssh_port"] = plan.SSHPort
		changed["ssh_work_dir"] = plan.SSHWorkDir
		messages = append(messages, "远端目标改好了")
	}
	return BubaoDataWriteResult{
		Message: strings.Join(messages, "；") + "。",
		Changed: changed,
	}, nil
}

// bubaoTaskEditFailure 说清楚哪一项没改成、已经改好了哪几项。
func bubaoTaskEditFailure(label string, err error, done []string) error {
	if len(done) == 0 {
		return fmt.Errorf("%s没改成：%w", label, err)
	}
	return fmt.Errorf("%s没改成：%w（已经改好的：%s）", label, err, strings.Join(done, "；"))
}
