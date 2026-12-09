/// 布宝的板面摘要 —— 手机上看的那一份。
///
/// 它是只读的：手机上看得到进度、点得进 Hub 侧的会话，但不能在这里插需求、
/// 不能停任务 —— 那是桌面端的活。
library;

/// 一件活在布宝板面上的样子。
class BubaoTask {
  /// 这件活的稳定身份（任务目录，或云端键）。
  final String key;

  /// 活的名字：用户交待的那件事。
  final String name;

  /// 它落在哪一段：running / waiting / settled。
  final String bucket;

  /// 后端的原话（协议词）。界面显示的是人话。
  final String status;

  /// 一句话的阶段（板面上那句 standing）。
  final String stage;

  /// 这件活跑在哪：local / cloud / remote。
  final String location;

  /// Hub 侧那个云端会话；本地活没有这一对。
  final String cloudInstance;
  final String cloudTask;

  /// 最后一次看到它的时间。
  final DateTime? updatedAt;

  const BubaoTask({
    required this.key,
    required this.name,
    required this.bucket,
    this.status = '',
    this.stage = '',
    this.location = '',
    this.cloudInstance = '',
    this.cloudTask = '',
    this.updatedAt,
  });

  /// 这件活有没有 Hub 侧的会话可跳。
  bool get hasHubSession => cloudInstance.isNotEmpty && cloudTask.isNotEmpty;

  factory BubaoTask.fromJson(Map<String, dynamic> json) {
    return BubaoTask(
      key: (json['key'] ?? '').toString().trim(),
      name: (json['name'] ?? '').toString().trim(),
      bucket: (json['bucket'] ?? '').toString().trim(),
      status: (json['status'] ?? '').toString().trim(),
      stage: (json['stage'] ?? '').toString().trim(),
      location: (json['location'] ?? '').toString().trim(),
      cloudInstance: (json['cloud_instance'] ?? '').toString().trim(),
      cloudTask: (json['cloud_task'] ?? '').toString().trim(),
      updatedAt: parseBubaoTime(json['updated_at']),
    );
  }
}

/// 手机读到的那一份板面摘要。
class BubaoStatus {
  /// 桌面端报过没有。没报过和报过 0 件是两回事。
  final bool available;

  final int running;
  final int waiting;
  final int settled;
  final List<BubaoTask> tasks;

  /// 这份摘要的时间。
  final DateTime? updatedAt;

  const BubaoStatus({
    required this.available,
    this.running = 0,
    this.waiting = 0,
    this.settled = 0,
    this.tasks = const [],
    this.updatedAt,
  });

  /// 桌面端还没报过：说「还没有」，不说「0 件在跑」。
  static const empty = BubaoStatus(available: false);

  factory BubaoStatus.fromJson(Map<String, dynamic> json) {
    final rawTasks = json['tasks'];
    final tasks = <BubaoTask>[];
    if (rawTasks is List) {
      for (final item in rawTasks) {
        if (item is Map) {
          tasks.add(BubaoTask.fromJson(Map<String, dynamic>.from(item)));
        }
      }
    }
    return BubaoStatus(
      available: json['available'] == true,
      running: bubaoCount(json['running']),
      waiting: bubaoCount(json['waiting']),
      settled: bubaoCount(json['settled']),
      tasks: tasks,
      updatedAt: parseBubaoTime(json['updated_at']),
    );
  }
}

/// 读一个件数。JSON 里的数字可能是 int，也可能是 double。
int bubaoCount(Object? raw) {
  if (raw is int) return raw;
  if (raw is num) return raw.toInt();
  return 0;
}

/// 读一个时间。读不出来就没有时间，不编一个。
DateTime? parseBubaoTime(Object? raw) {
  final value = (raw ?? '').toString().trim();
  if (value.isEmpty) return null;
  return DateTime.tryParse(value)?.toLocal();
}
