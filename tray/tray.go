package tray

// Options 系统托盘运行配置
type Options struct {
	Tooltip string // 托盘悬停提示文本
	URL     string // 操作台访问地址（用于菜单文案展示）
	IconICO []byte // ICO 图标字节数据
	OnOpen  func() // 点击图标或“打开操作台”菜单时触发
	OnQuit  func() // 点击“退出”菜单或收到退出信号时触发
}
