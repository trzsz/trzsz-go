## trzsz-go – Native trzsz Support for Local Shell Terminals and Go Applications

[![MIT License](https://img.shields.io/badge/license-MIT-green.svg?style=flat)](https://choosealicense.com/licenses/mit/)
[![GitHub Release](https://img.shields.io/github/v/release/trzsz/trzsz-go)](https://github.com/trzsz/trzsz-go/releases)
[![WebSite](https://img.shields.io/badge/WebSite-https%3A%2F%2Ftrzsz.github.io%2Fgo-blue?style=flat)](https://trzsz.github.io/go)
[![中文文档](https://img.shields.io/badge/%E4%B8%AD%E6%96%87%E6%96%87%E6%A1%A3-https%3A%2F%2Ftrzsz.github.io%2Fcn%2Fgo-blue?style=flat)](https://trzsz.github.io/cn/go)

**trzsz-go** is a CLI tool that enables native trzsz (trz / tsz) file transfer support in terminals with local shell support. It can also be embedded into Go-based terminal applications to provide native trzsz integration.

⭐ It's recommended to use the go version of `trzsz` on the server, use [trzsz-ssh ( tssh )](https://trzsz.github.io/tssh) on local.

_Please check [https://trzsz.github.io/py](https://trzsz.github.io/py) for more information about `trzsz ( trz / tsz )`._

### Installation

- Install with apt on Ubuntu

  <details><summary><code>sudo apt install trzsz</code></summary>

  ```sh
  sudo apt update && sudo apt install software-properties-common
  sudo add-apt-repository ppa:trzsz/ppa && sudo apt update

  sudo apt install trzsz
  ```

  </details>

- Install with apt on Debian

  <details><summary><code>sudo apt install trzsz</code></summary>

  ```sh
  sudo apt install curl gpg
  curl -s 'https://keyserver.ubuntu.com/pks/lookup?op=get&search=0x7074ce75da7cc691c1ae1a7c7e51d1ad956055ca' \
      | gpg --dearmor -o /usr/share/keyrings/trzsz.gpg
  echo 'deb [signed-by=/usr/share/keyrings/trzsz.gpg] https://ppa.launchpadcontent.net/trzsz/ppa/ubuntu jammy main' \
      | sudo tee /etc/apt/sources.list.d/trzsz.list
  sudo apt update

  sudo apt install trzsz
  ```

  </details>

- Install with dnf on Fedora / CentOS / RHEL

  <details><summary><code>sudo dnf install trzsz</code></summary>

  ```sh
  sudo dnf copr enable @trzsz/trzsz
  sudo dnf install trzsz
  ```

  </details>

- Install with yum on Legacy CentOS / RHEL

  <details><summary><code>sudo yum install trzsz</code></summary>

  - Install with [gemfury](https://gemfury.com/) repository.

    ```sh
    echo '[trzsz]
    name=Trzsz Repo
    baseurl=https://yum.fury.io/trzsz/
    enabled=1
    gpgcheck=0' | sudo tee /etc/yum.repos.d/trzsz.repo

    sudo yum install trzsz
    ```

  - Install with [wlnmp](https://www.wlnmp.com/install) repository. It's not necessary to configure the epel repository for trzsz.

    ```sh
    curl -fsSL "https://sh.wlnmp.com/wlnmp.sh" | bash

    sudo yum install trzsz
    ```

  </details>

- Install with yay on ArchLinux

  <details><summary><code>yay -S trzsz</code></summary>

  ```sh
  yay -Syu
  yay -S trzsz
  ```

  </details>

- Install with Homebrew on MacOS

  <details><summary><code>brew install trzsz-go</code></summary>

  ```sh
  brew install trzsz-go
  ```

  </details>

- Install with Chromebrew on ChromeOS

  <details><summary><code>crew install trzsz</code></summary>

  ```sh
  crew install trzsz
  ```

  </details>

- Install with scoop / winget / choco on Windows

  <details><summary><code>scoop install trzsz</code> / <code>winget install trzsz</code> / <code>choco install trzsz</code></summary>

  ```sh
  scoop install trzsz
  ```

  ```sh
  winget install trzsz
  ```

  ```sh
  choco install trzsz
  ```

  </details>

- Install with pixi / conda / mamba from [conda-forge](https://github.com/conda-forge/trzsz-feedstock)

  <details><summary><code>pixi global install trzsz</code> / <code>conda install trzsz</code> / <code>mamba install trzsz</code></summary>

  ```sh
  pixi global install trzsz
  ```

  ```sh
  conda install -c conda-forge trzsz
  ```

  ```sh
  mamba install -c conda-forge trzsz
  ```

  </details>

- Install with Go ( Requires go 1.26 or later )

  <details><summary><code>go install github.com/trzsz/trzsz-go/cmd/...@latest</code></summary>

  ```sh
  # latest release
  go install github.com/trzsz/trzsz-go/cmd/trz@latest
  go install github.com/trzsz/trzsz-go/cmd/tsz@latest
  go install github.com/trzsz/trzsz-go/cmd/trzsz@latest

  # latest development version (main branch)
  go install github.com/trzsz/trzsz-go/cmd/trz@main
  go install github.com/trzsz/trzsz-go/cmd/tsz@main
  go install github.com/trzsz/trzsz-go/cmd/trzsz@main
  ```

  The binaries are usually located in `~/go/bin/` ( `C:\Users\your_name\go\bin\` on Windows ).

  </details>

- Build from source ( Requires go 1.26 or later )

  <details><summary><code>sudo make install</code></summary>

  ```sh
  git clone --depth 1 https://github.com/trzsz/trzsz-go.git
  cd trzsz-go
  make
  sudo make install
  ```

  </details>

- Download from the [GitHub Releases](https://github.com/trzsz/trzsz-go/releases) and install locally

  <details><summary><code>download and install locally</code></summary>

  ```sh
  sudo apt install /tmp/trzsz_*.deb

  sudo dpkg -i /tmp/trzsz_*.deb

  sudo dnf install /tmp/trzsz_*.rpm

  sudo yum install /tmp/trzsz_*.rpm

  sudo rpm -i /tmp/trzsz_*.rpm

  tar zxvf trzsz_*.tar.gz && sudo cp trzsz_*/t* /usr/bin/
  ```

  </details>

### Usage

#### Use on the local computer

- Add `trzsz` before the shell to support trzsz ( trz / tsz ), e.g.:

  ```sh
  trzsz bash
  trzsz PowerShell
  trzsz ssh x.x.x.x
  ```

- Add `trzsz --dragfile` before the `ssh` to enable drag files and directories to upload, e.g.:

  ```sh
  trzsz -d ssh x.x.x.x
  trzsz --dragfile ssh x.x.x.x
  ```

#### Use on the jump server

- If using `tmux` on the jump server, use `trzsz --relay ssh` to login to the remote server, e.g.:

  ```sh
  trzsz ssh jump_server
  tmux
  trzsz --relay ssh remote_server
  ```

#### Use on the remote server

- Similar to lrzsz ( rz / sz ), command `trz` to upload files, command `tsz /path/to/file` to download files.

- For more information, check the website of trzsz: [https://trzsz.github.io/py](https://trzsz.github.io/py). 中文文档：[https://trzsz.github.io/cn/py](https://trzsz.github.io/cn/py)

### Suggestion

- It is recommended to set `alias ssh="trzsz ssh"` for convenience, `alias ssh="trzsz -d ssh"` for dragging files to upload.

- If using `tmux` on the local computer, run `tmux` ( without `trzsz` ) first, then `trzsz ssh` to login.

### Zmodem support

- Use `-z` or `--zmodem` to enable the `rz / sz` feature. e.g., `trzsz -z ssh remote_server`.

- `lrzsz` needs to be installed on the client ( local computer ). e.g., `brew install lrzsz`, `apt install lrzsz`, etc.

- `trzsz --zmodem ssh xxx` is not supported on Windows. You can use [trzsz-ssh ( tssh )](https://trzsz.github.io/tssh) instead, `tssh --zmodem xxx`.

- About the progress, the transferred and speed are not precise, there will be some deviation. It just indicating that the transfer is in progress.

### Clipboard integration

- Use `-o` or `--osc52` to enable the clipboard integration feature. e.g., `trzsz -o ssh remote_server`.

- Clipboard integration allows remote servers to write to the local clipboard via OSC52 sequences.

- On Linux, clipboard integration requires `xclip` or `xsel` command to be installed.

### Configuration

`trzsz` looks for configuration at `~/.trzsz.conf` ( `C:\Users\your_name\.trzsz.conf` on Windows ), e.g.:

```
DefaultUploadPath =
DefaultDownloadPath = /Users/username/Downloads/
AllowedAutoUploadDirs = ~/Downloads/ '/Users/username/My Documents/'
DragFileUploadCommand = trz -y
ProgressColorPair = B14FFF 00FFA3
ZmodemAutoRename = no
```

- If the `DefaultUploadPath` is not empty, the path will be opened by default while choosing upload files.

- If the `DefaultDownloadPath` is not empty, downloading files will be saved to the path automatically instead of asking each time.

  > ⚠️ **Security Warning:** Avoid setting `DefaultDownloadPath` when connecting to untrusted servers. If a server is compromised, an attacker could initiate file transfers and have files saved directly to the configured directory without prompting you to choose a destination. Existing files could also be overwritten if the attacker knows their filenames. Downloaded files are not executed automatically, but they could pose a security risk if you accidentally open or run them later.
  >
  > Leaving `DefaultDownloadPath` empty preserves the destination selection dialog for every incoming transfer. This gives you a chance to notice unexpected transfers and cancel them before any files are downloaded. Only configure a default download path for trusted servers.

- The `AllowedAutoUploadDirs` configures the directories allowed for automatic upload (without popping up a file selection dialog). You can configure one or multiple paths separated by spaces. If a path contains spaces, wrap the entire path in single or double quotes. The configured paths must be absolute paths or start with `~/`.

  > ⚠️ **Security Warning:** Use this feature with caution. If a server is compromised and the attacker knows or can guess the absolute paths of the configured directories, they could request that the client automatically upload files from those directories without prompting you for confirmation. Only include directories that you are comfortable allowing automatic uploads from, avoid directories containing sensitive files, and keep the configured paths as narrow as possible.

- The default value of `DragFileUploadCommand` is `trz`, configure it to `trz -y` if you want to overwrite the existing files, configure it to `rz` if you want to use `rz` to upload.

- The `ProgressColorPair` configures the color of the progress bar. You need to configure 2 colors and do not include `#`. The progress bar will gradient from the first color to the second color.

- The `ZmodemAutoRename` configures whether to automatically rename files when file name conflicts occur during Zmodem (`rz`/`sz`) transfers (corresponding to the `-E` option). Valid values are `on`, `true`, `yes`, `1`, `off`, `false`, `no`, and `0`. The default value is `no`.

To keep the last file extension when receiving a duplicate file, set the environment variable `TRZSZ_RENAME_STYLE=before-ext` on the receiving side. For example, another `report.csv` becomes `report (1).csv`, then `report (2).csv`. By default it becomes `report.csv.0`, then `report.csv.1`. With `before-ext`, if the parenthesized number would take the name over 255 bytes, the usual numeric suffix goes before the extension instead, as in `report.0.csv`. Directories, files without an extension and names like `.bashrc` keep the default numbering. Overwrite mode is unchanged.

### Trouble shooting

- If using [MSYS2](https://www.msys2.org/) or [Git Bash](https://www.atlassian.com/git/tutorials/git-bash) on windows, and getting an error `The handle is invalid`.

  - Install [winpty](https://github.com/rprichard/winpty) by `pacman -S winpty` in `MSYS2`.
  - `Git Bash` should have winpty installed, no need to install it manually.
  - Add `winpty` before `trzsz`, e.g.: `winpty trzsz ssh x.x.x.x`.

- The `/usr/bin/ssh` in [MSYS2](https://www.msys2.org/) and [Cygwin](https://www.cygwin.com/) is not supported yet, use the [OpenSSH](https://docs.microsoft.com/en-us/windows-server/administration/openssh/openssh_install_firstuse) instead.

  - In `MSYS2`, e.g.: `winpty trzsz /c/Windows/System32/OpenSSH/ssh.exe x.x.x.x`.
  - In `Cygwin`, e.g.: `trzsz "C:\Windows\System32\OpenSSH\ssh.exe" x.x.x.x`.
  - ⭐ Recommended to use [trzsz-ssh](https://trzsz.github.io/tssh) ( tssh ) instead, `tssh` is same as `trzsz ssh`.

- Dragging files doesn't upload?
  - Don't forget the `--dragfile` option. e.g.: `trzsz -d ssh x.x.x.x`.
  - Make sure the `trz` in one of the `PATH` directory on the server.
  - On Windows, make sure there is no `Administrator` on the title.
  - The `cmd` and `PowerShell` only support draging one file into it.
  - On the Windows Terminal, drag files to the top left where shows `Paste path to file`.

### Development

Want to write your own ssh client that supports trzsz? Please check the [go ssh client example](https://github.com/trzsz/trzsz-go/blob/main/examples/ssh_client.go).

### Screenshot

##### Windows

![windows trzsz ssh](https://trzsz.github.io/images/cmd_trzsz.gif)

##### Ubuntu

![ubuntu trzsz ssh](https://trzsz.github.io/images/ubuntu_trzsz.gif)

##### Drag files

![drag files ssh](https://trzsz.github.io/images/drag_files.gif)

### Contact

Feel free to email the author <lonnywong@qq.com>, or create an [issue](https://github.com/trzsz/trzsz-go/issues). Welcome to join the QQ group: 318578930.

### Sponsor

[❤️ Sponsor trzsz ❤️](https://github.com/trzsz), buy the author a drink 🍺 ? Thank you for your support!
