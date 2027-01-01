"""Register this working tree for the current desktop user. No autostart."""
from pathlib import Path
import os
import shutil
import subprocess
import tempfile

APP_ID = 'io.shadowagent.Shadow'
ROOT = Path(__file__).resolve().parent
BINARY = ROOT / 'dist' / 'shadow-agent'


def exec_arg(path):
    text = str(path)
    if '=' in text or any(ord(c)<32 for c in text):
        raise ValueError("请选择不含等号、换行符或控制字符的安装路径")
    quoted = ''.join('\\' + c if c in ('\\', '"', '$', chr(96)) else c for c in text)
    return '"' + quoted.replace('\\', '\\\\').replace('%', '%%') + '"'


def place(file, data, check=False):
    file.parent.mkdir(parents=True, exist_ok=True)
    if file.is_symlink():
        raise FileExistsError(file)
    if check and file.exists() and b'X-ShadowAgent-Managed=true' not in file.read_bytes().splitlines():
        raise FileExistsError(f"不会覆盖已有启动器 {file}")
    with tempfile.NamedTemporaryFile(dir=file.parent, suffix=file.suffix, delete=False) as f:
        tmp = Path(f.name)
        f.write(data)
    try:
        if check and shutil.which('desktop-file-validate'):
            subprocess.run(['desktop-file-validate', str(tmp)], check=True)
        tmp.chmod(0o644)
        tmp.replace(file)
    finally:
        tmp.unlink(missing_ok=True)


def main():
    if not BINARY.is_file() or not os.access(BINARY, os.X_OK):
        raise SystemExit("请先运行 bash build.sh")
    home = Path.home()
    base = Path(os.getenv('XDG_DATA_HOME') or home / '.local/share')
    if not base.is_absolute():
        base = home / '.local/share'
    desktop = f"""[Desktop Entry]
Type=Application
Version=1.0
Name=Shadow Agent
Comment=Manage local projects and authorized agent connections
Comment[zh_CN]=管理本地项目和 Agent 连接
Exec={exec_arg(BINARY)}
Icon={APP_ID}
Terminal=false
StartupNotify=false
Categories=Development;
X-ShadowAgent-Managed=true
"""
    file = base / 'applications' / (APP_ID + '.desktop')
    place(base / 'icons/hicolor/scalable/apps' / (APP_ID + '.svg'), (ROOT / 'shadow.svg').read_bytes())
    place(file, desktop.encode(), True)
    if file.read_bytes() != desktop.encode():
        raise OSError("启动器写入后校验失败")
    if base == home / ".local/share":
        place(BINARY.parent / "launcher-installed.txt", b"desktop entry and icon installed\n")
    print('已安装', file)
    print('程序', BINARY)


if __name__ == '__main__':
    main()
