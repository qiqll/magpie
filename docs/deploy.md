# 部署 magpie 和 magpie-console（Linux 服务器）

本页两部分：magpie 本身的首次安装与日常更新，以及 magpie-console 的取得、安装和更新。
同一台机器上再部署一套（用系统服务、不带 `--user`）见第 7 节。

magpie-console 是独立项目，源码在私有仓库
<https://github.com/qiqll/magpie-console>（`main` 分支），有自己的二进制，
只通过 HTTP 调用 magpie 的 `/v1/magpie/area-admin/*`（11-27 与上游同步前是 `/v1/magpie/admin/*`，那个路径现在是上游的管理 API；console 要随 magpie 一起更新到新路径）。**magpie 没有启动
console 的参数**：`magpie daemon install --web` 只装 magpie 自己，console 要
单独装成一个 systemd 用户服务。

更完整的说明在 console 仓库：`README.md`（运行、备份、部署要点）和
`docs/operator.md`（超级管理员从零开始）。区域与密钥在 magpie 一侧的实现见
[subsystems/areas.md](subsystems/areas.md)；`magpie daemon` 的全部参数见
[reference.md](reference.md)。

推荐布局：两者在同一台 Linux 机器上，console 经 loopback 访问 magpie。

| | 监听 | 说明 |
| --- | --- | --- |
| magpie 网关 | `127.0.0.1:3425` | console 经这里调用 admin 接口 |
| magpie 页面 | `127.0.0.1:3430` | 只在本机，经 SSH 隧道打开 |
| magpie-console | `0.0.0.0:7790`（可改） | 明文 HTTP，给区域管理员用 |

## 1. magpie 作为服务运行

```sh
sudo install magpie /usr/local/bin/
sudo loginctl enable-linger "$USER"      # 开机即起，没人登录也运行
magpie daemon install --web              # 网关 127.0.0.1:3425，页面 127.0.0.1:3430
magpie daemon status                     # 打印页面链接 http://127.0.0.1:3430/?k=…
```

在自己电脑上开隧道，再打开 `daemon status` 打印的链接：

```sh
ssh -L 3430:127.0.0.1:3430 op@<服务器>
```

### 更新 magpie（服务器上从源码）

服务器上有一份本仓库的 checkout，`origin` 指向推送 `flyingfish` 分支的远程。
本机测试通过、推送到远程后，在服务器上：

```sh
cd <magpie 源码目录>
git pull
git merge --ff-only origin/flyingfish      # 只快进；本地有分叉时会拒绝，不会产生合并提交
git log --oneline -1                       # 确认是刚推送的那个提交
make cli                                   # CGO_ENABLED=0、-tags nogui，生成 ./magpie
sudo install -m 0755 ./magpie "$(command -v magpie)"   # 覆盖服务正在用的那个二进制
systemctl --user restart magpie
journalctl --user -u magpie -n 30 --no-pager           # 看启动日志有没有报错
```

- `make cli` 是不带窗口的版本（`nogui`），服务器用它就够了；需要 Go 1.26。
- `"$(command -v magpie)"` 要和服务的 `ExecStart` 是同一个路径
  （`systemctl --user cat magpie` 可以看到），否则重启后还是旧版本。
- 重启会断开正在进行的请求；客户端会重试，但最好挑空闲时间。
- 回退：`git checkout <上一个提交>`，再 `make cli`、`install`、`restart`。

## 2. 在 magpie 页面里准备

1. **供应商**：加好要开放给区域的 API key 提供方（console 的"可添加的提供方"
   只列出 magpie 里已有的）。订阅类不需要这一步。
2. **网关 → 区域 → 控制台密钥 → 生成**。页面不显示密钥，只复制到你电脑的
   剪贴板。
3. **管理员允许列表**留空即可：同机部署时本机总是允许。

## 3. 取得 console 源码

仓库 `https://github.com/qiqll/magpie-console` 是**私有**的。服务器上直接
`git clone https://github.com/qiqll/magpie-console.git` 会要求输入账号和密码；
GitHub 从 2021 年起不再接受账号密码，填登录密码会报
`Password authentication is not supported for Git operations`。Password 一栏
要填 token，或者改用下面任一种方式。三选一：

- A 谁都能用，只要这个 GitHub 账号能看到仓库（owner 或被邀请的协作者）。
- B 和 C 由仓库 owner（qiqll）在 GitHub 上操作：fine-grained token 只能选
  token 主人名下的仓库，deploy key 只有仓库管理员能加。协作者选 A。

### 方式 A：gh 登录（最省事）

```sh
gh auth login            # GitHub.com → HTTPS → 让 gh 配置 git 凭据 → 浏览器或粘贴 token
gh repo clone qiqll/magpie-console
```

`gh auth login` 用的是你自己的账号，权限比只读宽：服务器上通常没有 keyring，
gh 的 token 明文存在 `~/.config/gh/hosts.yml`，能读写你所有的仓库。服务器是
多人共用的就选 B 或 C；clone 完不再需要时 `gh auth logout`（之后 `git pull`
也要重新登录）。
服务器没装 gh 时见 <https://github.com/cli/cli/blob/trunk/docs/install_linux.md>。

### 方式 B：只读 fine-grained token

1. GitHub 网页：**Settings → Developer settings → Personal access tokens →
   Fine-grained tokens → Generate new token**。
2. **Repository access** 选 *Only select repositories*，只勾
   `qiqll/magpie-console`；在 **Permissions** 里加 **Contents: Read-only**
   （Metadata 会自动是只读），其他都不给。设一个过期时间。
3. 服务器上：

   ```sh
   git clone https://github.com/qiqll/magpie-console.git
   # Username: 你的 GitHub 用户名
   # Password: 粘贴上一步的 token（不是登录密码；输入时不回显）
   ```

以后每次 `git pull` 都会再问。想让它记住，clone 时就带上 `store`：

```sh
git clone -c credential.helper=store https://github.com/qiqll/magpie-console.git
```

（已经 clone 过的，`git -C magpie-console config credential.helper store`，
下一次 `git pull` 再输一次 token 后就记住了。）

`store` 把 token **明文**写进 `~/.git-credentials`（权限 600，本用户和 root
可读）。只给了这一个仓库的只读权限，泄露了也只能读这份源码；到期或不用了在
GitHub 上 revoke，并删掉 `~/.git-credentials` 里那一行。不想落盘就用
`git -C magpie-console config credential.helper 'cache --timeout=3600'`
（只在内存里存一小时）。

### 方式 C：只读 deploy key（SSH）

服务器上生成一把只给这个仓库用的钥匙：

```sh
mkdir -p -m 700 ~/.ssh
ssh-keygen -t ed25519 -f ~/.ssh/magpie-console-deploy -N "" -C "magpie-console deploy"
cat ~/.ssh/magpie-console-deploy.pub
```

把打印出的公钥加到 GitHub 仓库 **Settings → Deploy keys → Add deploy key**，
**不要**勾 *Allow write access*。然后在 `~/.ssh/config` 里给它一个别名：

```
Host github-magpie-console
    HostName github.com
    User git
    IdentityFile ~/.ssh/magpie-console-deploy
    IdentitiesOnly yes
```

`~/.ssh/config` 不能让别人可写，否则 ssh 拒绝读它：`chmod 600 ~/.ssh/config`。
用别名 clone：

```sh
ssh -T github-magpie-console      # 首次会问是否信任 github.com 的 host key，见下
git clone github-magpie-console:qiqll/magpie-console.git
```

`ssh -T` 首次打印的 ED25519 指纹应是
`SHA256:+DiY3wvvV6TuJJhbpZisF/zLDA0zPMSvHdkr4UvCOqU`（以 GitHub 的
[SSH key fingerprints](https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/githubs-ssh-key-fingerprints)
页面为准），对上了再输 `yes`；之后看到 "successfully authenticated" 即可。

deploy key 只对这一个仓库有效、只读，`git pull` 不再问密码。

已经用 HTTPS clone 过、想换成 deploy key：

```sh
git -C magpie-console remote set-url origin github-magpie-console:qiqll/magpie-console.git
```

## 4. 编译并安装 console

需要 Go 1.26。在服务器上编译（服务器不装 Go 时在 Mac 上交叉编译，见本节后面的
「不在服务器上编译」）：

```sh
cd magpie-console
CGO_ENABLED=0 go build -o magpie-console .
sudo install magpie-console /usr/local/bin/            # 服务记的是二进制的绝对路径

magpie-console init                                    # 上级用户名和密码（至少 10 位）
MAGPIE_URL=http://127.0.0.1:3425 magpie-console set-key
#   粘贴第 2 步的控制台密钥；显示 "Kept." 表示 magpie 确认了它是 console key
magpie-console install-service --addr 0.0.0.0:7790 --magpie http://127.0.0.1:3425
systemctl --user is-active magpie-console              # active
journalctl --user -u magpie-console -f                 # 日志
```

`install-service` 写 `~/.config/systemd/user/magpie-console.service` 并
enable、restart。改设置就带新参数再跑一次；`magpie-console uninstall-service`
停止并删除服务，数据保留。

不用 systemd 时前台运行：

```sh
MAGPIE_URL=http://127.0.0.1:3425 MAGPIE_CONSOLE_ADDR=0.0.0.0:7790 magpie-console serve
```

浏览器打开 `http://<服务器 IP>:7790/`，用 `init` 建的账号登录，在**用户 → 新建
用户**里给每个区域建下级。

### 不在服务器上编译：Mac 上交叉编译后 scp

服务器没装 Go，或者不想把源码放到服务器上时，在 Mac 的 console 目录里编译
Linux 版本再拷过去。console 用纯 Go 的 sqlite，`CGO_ENABLED=0` 编出来是静态
二进制，不依赖服务器上的库。先在服务器上 `uname -m` 看架构：`x86_64` 用
`amd64`，`aarch64` 用 `arm64`。

```sh
cd <Mac 上的 magpie-console 目录>
git pull
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o magpie-console-linux .
#   ARM 服务器把 GOARCH=amd64 换成 GOARCH=arm64，其余不变
scp magpie-console-linux op@<服务器>:~/magpie-console.new
```

拷到自己家目录而不是 `/tmp`：`/tmp` 人人可写，多人服务器上别人可以抢先建好
同名文件，在 `sudo install` 之前换掉内容。服务器上：

```sh
sudo install -m 0755 ~/magpie-console.new /usr/local/bin/magpie-console      # 首次安装
sudo install -m 0755 ~/magpie-console.new "$(command -v magpie-console)"     # 更新：和服务的 ExecStart 同一路径
rm ~/magpie-console.new
```

首次安装接着跑上面的 `init`、`set-key`、`install-service`；更新时接着
`systemctl --user restart magpie-console`。

### 更新 console

和更新 magpie 一样，在服务器的 console 源码目录里：

```sh
cd <console 源码目录>
git checkout main                          # 回退过的话先回到分支上
git pull --ff-only                         # 只快进；方式 B 没存凭据时会再问，Password 栏粘贴 token
git log --oneline -1                       # 确认是刚推送的那个提交
CGO_ENABLED=0 go build -o magpie-console .
sudo install -m 0755 magpie-console "$(command -v magpie-console)"   # 和服务的 ExecStart 同一路径
systemctl --user restart magpie-console
journalctl --user -u magpie-console -n 30 --no-pager
```

- `"$(command -v magpie-console)"` 要和 `systemctl --user cat magpie-console`
  里 `ExecStart` 的路径一致，否则重启后还是旧版本。
- 在 Mac 上编译的，按上一节交叉编译、`scp`、`install`，再 `restart`。
- 回退：`git checkout <上一个提交>`，再编译、`install`、`restart`；下次更新
  先 `git checkout main`（上面第一行）。数据目录不随版本变，更新前可以先 `magpie-console backup` 一份（见第 6 节）。

## 5. 安全

- console 对外是**明文 HTTP**，密码和 cookie 可被同网段抓包。用防火墙只放行
  内网网段：

  ```sh
  sudo ufw status                      # inactive 时规则不生效
  sudo ufw allow 22/tcp                # 先放行 SSH
  sudo ufw allow from 192.168.1.0/24 to any port 7790 proto tcp
  sudo ufw default deny incoming
  sudo ufw enable
  ```

  或只监听内网网卡：`install-service --addr <内网 IP>:7790`。
- 跨不可信网络访问时放在 HTTPS 反向代理后，设 `MAGPIE_CONSOLE_SECURE=1` 和
  `MAGPIE_CONSOLE_PROXY=1`，再 `install-service --addr 127.0.0.1:7790`。
- console 不在 magpie 本机时，magpie 要开"共享到局域网"，并把 console 机器的
  IP 加入管理员允许列表；此时 console key 在网络上明文传输。

## 6. 备份与恢复

数据在 `~/.magpie-console`（或 `MAGPIE_CONSOLE_DATA`）：`console.db` 和
`master.key`，**必须一起备份**。

```sh
magpie-console backup /backup/console-2026-11-19      # 运行中也可以，目标须是新目录

systemctl --user stop magpie-console
mv ~/.magpie-console ~/.magpie-console.old            # restore 不覆盖已有数据
magpie-console restore /backup/console-2026-11-19
systemctl --user start magpie-console
```

设了 `MAGPIE_CONSOLE_SECRET` 时主密钥不在文件里，要另行保管。

## 7. 同一台机器上再部署一套（系统服务）

已经按第 1、4 节跑着一套 magpie 和 console 时，可以在同一台机器上再起一套，
互不影响。`magpie daemon install` 和 `magpie-console install-service` 只写
systemd **用户**单元，第二套要自己写 `/etc/systemd/system/` 下的系统单元，
用 `systemctl`（不带 `--user`）管理，开机即起，不需要 `enable-linger`。

两套要分开三样：端口、数据目录、运行身份。用一个专用系统用户跑第二套，它有
自己的 HOME，magpie 的设置和账号、console 的数据库就自然和第一套分开。

| | 第一套 | 第二套（示例） |
| --- | --- | --- |
| 运行身份 | 你自己（用户单元） | 系统用户 `magpie2` |
| 数据 | `~/.config/magpie`、`~/.magpie-console` | `/var/lib/magpie2/.config/magpie`、`/var/lib/magpie2/.magpie-console` |
| magpie 网关 | `127.0.0.1:3425` | `127.0.0.1:3525`（`MAGPIE_ADDR`） |
| magpie 页面 | `127.0.0.1:3430` | `127.0.0.1:3530`（`--web=`） |
| magpie-console | `0.0.0.0:7790` | `127.0.0.1:7791`（`MAGPIE_CONSOLE_ADDR`） |

以下命令以 root 运行。

### 用户和二进制

```sh
useradd --system --create-home --home-dir /var/lib/magpie2 --shell /sbin/nologin magpie2

# 二进制放在 magpie2 读得到的地方；第一套的在 /root 或家目录下时，magpie2 进不去
install -m 0755 "$(command -v magpie)" /usr/local/bin/magpie
install -m 0755 "$(command -v magpie-console)" /usr/local/bin/magpie-console
sudo -u magpie2 /usr/local/bin/magpie --version         # 能打印版本即可
```

以后更新时，第一套服务 `ExecStart` 用的那个文件和 `/usr/local/bin` 下这个都要
覆盖，两套分别重启。

### magpie

页面的密钥固定写在单元里，链接重启后不变：

```sh
KEY=$(openssl rand -hex 20); echo "$KEY"    # 记下来，打开页面要用

cat > /etc/systemd/system/magpie2.service <<UNIT
[Unit]
Description=magpie (second instance)
After=network-online.target
Wants=network-online.target

[Service]
User=magpie2
Group=magpie2
WorkingDirectory=/var/lib/magpie2
Environment=HOME=/var/lib/magpie2
Environment=PATH=/usr/local/bin:/usr/bin:/bin
Environment=MAGPIE_ADDR=127.0.0.1:3525
Environment=MAGPIE_WEB_KEY=$KEY
ExecStart=/usr/local/bin/magpie serve --web=127.0.0.1:3530
Restart=on-failure
RestartSec=3

[Install]
WantedBy=multi-user.target
UNIT
chmod 600 /etc/systemd/system/magpie2.service          # 里面有密钥

systemctl daemon-reload
systemctl enable --now magpie2
systemctl is-active magpie2                            # 过几秒再看一次，仍是 active
ss -ltnp | grep -E ':3525|:3530'                       # 网关和页面都在监听
journalctl -u magpie2 -n 30 --no-pager
```

- 监听地址写在 `--web=` 后面。`magpie serve` 不认 `--addr`，写了会以
  `unknown "--addr"` 退出并不停重启。
- `daemon install` 会把当前 shell 的 `PATH`、代理变量和 nvm 的 node 带进服务，
  手写的单元不会。插件要 node，或出网要代理时，自己加 `Environment=PATH=…`、
  `Environment=HTTPS_PROXY=…`。
- 经反向代理对外时加 `Environment=MAGPIE_WEB_URL=<外部地址>`，打印的链接才对。
- `magpie daemon status/restart` 只管用户单元，管不到它；用
  `systemctl restart magpie2`、`journalctl -u magpie2 -f`。
- `journalctl -u magpie2 -f` 里每次调用记一行：成功的 `gateway: … succeeded: 200 after …`、
  失败的 `gateway: … failed: …`。同一 agent、provider、模型、状态的重复调用（失败另按错误
  内容区分）一分钟内只记一行，期间的次数并到该 key 的下一行；一分钟内超过 256 个 key 时，
  新 key 不再记。不需要 `MAGPIE_DEBUG`（它把每条请求的原始格式都打出来）。

页面打开后按第 2 节准备：供应商、控制台密钥都要在**这一套**的页面里重新做，
第一套里的不会带过来。

### magpie-console

`init` 和 `set-key` 用 `magpie2` 的身份跑，`-H` 让数据写进
`/var/lib/magpie2/.magpie-console`，而不是第一套的 `~/.magpie-console`；
`MAGPIE_URL` 指向第二套的网关 3525：

```sh
cd /var/lib/magpie2
sudo -u magpie2 -H /usr/local/bin/magpie-console init
sudo -u magpie2 -H env MAGPIE_URL=http://127.0.0.1:3525 /usr/local/bin/magpie-console set-key
#   粘贴第二套页面里生成的控制台密钥；显示 "Kept." 才算成功

cat > /etc/systemd/system/magpie2-console.service <<'UNIT'
[Unit]
Description=magpie-console (second instance)
After=network-online.target magpie2.service
Wants=network-online.target

[Service]
User=magpie2
Group=magpie2
WorkingDirectory=/var/lib/magpie2
Environment=HOME=/var/lib/magpie2
Environment=MAGPIE_URL=http://127.0.0.1:3525
Environment=MAGPIE_CONSOLE_ADDR=127.0.0.1:7791
ExecStart=/usr/local/bin/magpie-console serve
Restart=on-failure
RestartSec=3

[Install]
WantedBy=multi-user.target
UNIT

systemctl daemon-reload
systemctl enable --now magpie2-console
systemctl is-active magpie2-console
journalctl -u magpie2-console -n 30 --no-pager
```

第一套 console 的单元里还有别的 `MAGPIE_CONSOLE_*`（`systemctl --user cat
magpie-console` 可以看到）就照抄过来。`MAGPIE_CONSOLE_SECURE=1` 只在 nginx 是
https 时设，http 下设了会登录不上。备份：
`sudo -u magpie2 -H /usr/local/bin/magpie-console backup /var/lib/magpie2/backup-$(date +%F)`。

### nginx

复制第一套的配置，例如
`cp /etc/nginx/conf.d/magpie-test.conf /etc/nginx/conf.d/magpie-test2.conf`，
然后逐项改：

| 项 | 改成 | 漏改的后果 |
| --- | --- | --- |
| `listen` | 一个新的对外端口 | 和第一套抢同一个端口 |
| `proxy_pass` | magpie 页面 `http://127.0.0.1:3530`，console `http://127.0.0.1:7791` | 新端口打开的还是第一套 |
| `upstream` 名（有的话） | 新名字，里面的 server 也改端口 | `nginx -t` 报 duplicate upstream |
| `server_name`（用域名时） | 新域名 | 两个 server 块只有一个生效 |

```sh
grep -nE 'listen|server_name|proxy_pass|upstream|server 127' /etc/nginx/conf.d/magpie-test2.conf
nginx -t && systemctl reload nginx
```

页面的端口也接网关的 `/v1/…`，一个 location 就同时服务页面和客户端；它要能转
WebSocket（`Upgrade`/`Connection` 头）、不缓冲（`proxy_buffering off`），
`proxy_read_timeout` 放长，第一套的配置有这些就照抄。经 nginx 进来的客户端
需要第二套页面里启用的网关密钥（见 [reference.md](reference.md) 里反向代理一节），
不要为省事设 `MAGPIE_TRUST_PROXY=1`。用了防火墙的，按第 5 节只给内网放行新端口。

## 8. Claude 账号放进 docker 容器（claudectr）

让一个已保存的 Claude 账号在自己的容器里跑 Claude Code，而不是直接在服务器上
跑：每个账号一个常驻容器、一个只能经 magpie 代理出网的内部网络。原理、安全
取舍和已知限制见 [subsystems/claude-containers.md](subsystems/claude-containers.md)。
下面以第 7 节的第二套（系统用户 `magpie2`，uid 993、gid 992）为例，命令以 root
运行；第一套照做时把路径、用户换成自己的。

### 前提

- Linux 服务器上的 docker（不是 Docker Desktop），`docker version` 能连上。
- 运行 magpie 的用户能用 docker：rootful 时把它加进 docker 组（等同于给了
  root），rootless 时用这个用户自己的 rootless dockerd。
- 先在 magpie 页面里把账号登录好，**不进容器时请求能用**。过期的账号进了容器也
  一样不能用，先排除。

```sh
usermod -aG docker magpie2
sudo -u magpie2 -H docker ps                       # 不报 permission denied
id magpie2                                         # 记下 uid、gid，下面配置要用
```

### 用单独的二进制，不动正在跑的服务

新版本先放成另一个文件，只改要测的那一套的 `ExecStart`，回退时删掉 override：

```sh
make cli                                           # 源码目录，flyingfish 分支
install -m 0755 ./magpie /usr/local/bin/magpie-docker
systemctl edit magpie2.service
```

在编辑器**上方空白区**（不是下面带 `#` 的原文件）写：

```ini
[Service]
Environment=PATH=/usr/local/bin:/usr/bin:/bin
ExecStart=
ExecStart=/usr/local/bin/magpie-docker serve --web=127.0.0.1:3530
```

空的 `ExecStart=` 那行不能省，它清掉原来的值。核对后先不重启：

```sh
systemctl daemon-reload
systemctl cat magpie2.service | grep ^ExecStart    # 最后一行是 magpie-docker
```

回退：`rm -r /etc/systemd/system/magpie2.service.d && systemctl daemon-reload &&
systemctl restart magpie2`。

### 配置文件

位置：`<HOME>/.config/magpie/claude-containers.json`，在 `settings.json` 旁边。
第二套是 `/var/lib/magpie2/.config/magpie/claude-containers.json`。

下面所有 `claude-ctr` 命令**都要以服务的身份、带服务的环境、用新二进制**跑，
否则改到的是 root 的配置：

```sh
M='sudo -u magpie2 -H env HOME=/var/lib/magpie2 MAGPIE_ADDR=127.0.0.1:3525 /usr/local/bin/magpie-docker'
```

最小配置（第一次上线就用这个，跑通后再加别的）：

```sh
sudo -u magpie2 -H tee /var/lib/magpie2/.config/magpie/claude-containers.json <<'JSON'
{ "enabled": true, "defaults": { "uid": 993, "gid": 992 } }
JSON
```

**uid/gid 怎么填**（填错了容器写不进账号目录，健康检查失败）：

| docker | `uid` / `gid` |
| --- | --- |
| rootful，magpie 以普通用户跑 | 写这个用户的 uid、gid（`id magpie2`） |
| rootful，magpie 以 root 跑 | 写 `0`、`0`（容器里的 root 就是宿主 root，只建议测试用） |
| rootless | **不写**，自动取 0，映射回跑 dockerd 的那个用户 |

完整示例：

```json
{
  "enabled": true,
  "signIn": "container",
  "defaults": {
    "uid": 993,
    "gid": 992,
    "user": "dev",
    "home": "/home/dev",
    "workDir": "/home/dev/work",
    "hostname": "devbox",
    "cpus": 1,
    "memoryMiB": 1024,
    "pidsLimit": 512,
    "idleStopMinutes": 120,
    "env": { "TZ": "Asia/Singapore", "LANG": "en_US.UTF-8", "SHELL": "/bin/bash" }
  },
  "accounts": {
    "a0@example.com": {
      "enabled": true,
      "hostname": "mbp-alice",
      "env": { "TZ": "America/Los_Angeles" }
    },
    "b0@example.com": {
      "enabled": true,
      "hostname": "dev-tokyo",
      "memoryMiB": 2048,
      "idleStopMinutes": -1,
      "env": { "TZ": "Asia/Tokyo" }
    }
  }
}
```

顶层，对所有账号生效：

| 项 | 作用 |
| --- | --- |
| `enabled` | 总开关 |
| `signIn` | `"container"`：新账号也在一次性容器里登录（页面给链接和填码框）；不写就在服务器上登录 |
| `image` | 换镜像；不写用 `claude-ctr image build` 建的 |
| `network` | 账号网络名的前缀，一般不改 |
| `docker` | `cli`、`context`、`host`：用哪个 docker；不写用默认的 |
| `callback` | 回调地址；保持 `auto` 或不写 |

`defaults` 和 `accounts.<邮箱>`：账号里写了的项优先，没写的取 `defaults`，再没
写的取内置默认：

| 项 | 作用 | 内置默认 |
| --- | --- | --- |
| `enabled` | 只写在账号下：这个账号进不进容器；`claude-ctr enable` 会写 | — |
| `uid` / `gid` | 容器里的用户 id，见上表 | 1000（rootless 下 0） |
| `user` / `home` | 用户名、家目录 | `dev` / `/home/dev` |
| `workDir` | Claude 看到的工作目录 | `/home/dev/work` |
| `hostname` | 主机名 | `devbox` |
| `env` | `TZ`、`LANG`、`SHELL` 等；名字带 TOKEN、KEY、SECRET、PASSWORD、AUTH 的被拒 | TZ 跟服务器、`en_US.UTF-8`、`/bin/bash` |
| `cpus` / `memoryMiB` / `pidsLimit` | 资源上限；内存也决定一个容器同时几个运行（1 GiB 6 个） | 1 / 1024 / 512 |
| `idleStopMinutes` | 空闲多久停容器，下次请求自动起；账号下写 `-1` 表示不跟 `defaults` 停 | 不停 |

容易填错的：

- `TZ` 要写 IANA 名字，如 `Asia/Singapore`、`Asia/Shanghai`。写成
  `Singapore/Singapore` 这种不存在的名字不会报错，容器悄悄按 UTC 走。核对：
  `docker exec <容器> sh -c 'date; date -u'` 两行应差出时差。
- `LANG`（和 `LC_*`）可以每个账号写自己的，比如 `de_DE.UTF-8`：`claude-ctr image build` 会把配置里
  所有账号写到的 UTF-8 语言一起生成进镜像（总带 `en_US.UTF-8`）。镜像的 tag 随语言列表变，所以
  **新增一种语言后要重跑 `claude-ctr image build`**，容器在空闲时按新镜像重建（或 `claude-ctr
  recreate <邮箱>`）；build 之前旧容器照旧跑、不会被删，日志会提示去 build。写成非 UTF-8 或拼不对的
  名字（如 `de_DE`、`German`）时，build 和账号的下一次运行都会报错并指出是哪个账号。`vi_VN`、
  `ca_ES@valencia` 这类 glibc 不带 `.UTF-8` 的名字两种写法都行。核对：
  `docker exec <容器> sh -c 'locale -a; echo $LANG'`。
- 出口 IP 不在这个文件里：容器只经 magpie 的代理出网，用的是 magpie 里给
  Claude 配的代理，所有账号共用。
- 内核版本（`uname -r`）是服务器自己的，容器改不了，Claude 会看到。阿里云的
  `alnx` 内核会显出来；介意就把 magpie 放在 Debian / Ubuntu 的服务器上。

### 上线一个账号

```sh
$M claude-ctr image build                          # 建镜像；改了 uid/gid/user 也要重跑
$M claude-ctr tools update                         # 下载 Linux 版 Claude Code，放入本 magpie
$M claude-ctr enable <账号>                        # 只写配置，不建容器（邮箱，或 setup-token 账号的名字）
$M claude-ctr status                               # 显示 not made yet，没有报错原因
systemctl restart magpie2                          # 第一次切到新二进制时要重启
readlink /proc/$(systemctl show -p MainPID --value magpie2)/exe   # /usr/local/bin/magpie-docker
```

**容器在这个账号第一次真正用到 Claude Code 时才建**（一轮请求、预热、模型测
试、读用量都算），先建账号自己的内部网络，再建容器，再做健康检查。用这个账号
发一轮带工具调用的请求，然后核对：

```sh
$M claude-ctr status                               # running
K=$(docker ps --filter name=magpie-claude- --format '{{.Names}}' | head -1)
docker exec $K id                                  # uid=993 gid=992
docker exec $K sh -c 'echo $HOME; hostname; pwd; date'
NET=$(docker inspect -f '{{range $k,$v := .NetworkSettings.Networks}}{{$k}}{{end}}' $K)
docker network inspect $NET -f '{{.Name}} internal={{.Internal}}'   # internal=true
ss -ltnp | grep magpie-docker                      # 回调和代理只在 172.x.0.1 上，不在 0.0.0.0
docker exec $K bash -c 'timeout 3 bash -c "exec 3<>/dev/tcp/1.1.1.1/443" && echo 不对 || echo 外网不通'
```

页面里也能看：Providers › Claude Code 的编辑器多一行「在容器中运行的账号」，列
出每个账号的状态（尚未创建、运行中、已停止、在本机运行）和出错原因；只显示，
不能在这里改。

### 临时挡住容器连服务器上的其他服务

账号网络是内部网络，出不了服务器，但**能连到服务器上所有监听 `0.0.0.0` 的服
务**（实测 22 和另一套 magpie 的 3430 能连上；T-326 修复中）。修好之前给每个
账号网络加一条：

```sh
GW=$(docker network inspect $NET -f '{{range .IPAM.Config}}{{.Gateway}}{{end}}')
for p in 22 3430; do docker exec $K bash -c "timeout 3 bash -c 'exec 3<>/dev/tcp/$GW/$p' && echo $p 连上 || echo $p 不通"; done
BR=br-$(docker network inspect $NET -f '{{.Id}}' | cut -c1-12)
iptables -I INPUT -i $BR -p tcp -m multiport --dports 22,3430 -j DROP   # 端口按 ss -ltn 里 0.0.0.0 的列
```

规则跟着网卡走，账号网络删掉重建后要再加。

### 再加一个账号

1. 在页面里登录新账号（或配置写了 `"signIn": "container"` 时在容器里登录）。容器模式下登录页多出「时区」「语言」两栏，默认显示 `defaults.env` 的 TZ/LANG；改了的随登录容器一起用，登录成功后写进 `accounts.<新账号>.env`，之后它的常驻容器用同样的值。重新登录已有账号时，登录容器直接用该账号条目的设置。新语言（镜像里没有的）要重跑 `claude-ctr image build`。
2. 要单独设置的，在 `accounts` 下加一段，可以在登录之前先写好。
3. `$M claude-ctr enable <新账号>`。不用重启 magpie，每次请求都会读这个文件。
4. 发一轮请求，它会有自己的容器和网络，和别的账号隔开。别忘了按上一节给新网络
   加 iptables 规则。

### 改配置、下线、回退

| 操作 | 命令 | 什么时候生效 |
| --- | --- | --- |
| 改 `hostname`、`env`、资源、`workDir` | 改文件后 `$M claude-ctr recreate <账号>` | recreate 只删容器，**下一次请求**按新配置建；不 recreate 也会在容器空闲时重建 |
| 改 `uid`、`gid`、`user` | `$M claude-ctr image build`，再 `recreate` | 同上 |
| 给账号写一种新语言（`LANG`/`LC_*`） | `$M claude-ctr image build`，再 `recreate` | build 之前容器照旧跑（不删），日志提示去 build |
| **升级 magpie 后**（这一版改了 Dockerfile） | `$M claude-ctr image build` 一次 | 旧容器在 build 之前照旧跑，build 后空闲时按新镜像重建 |
| 一个账号回服务器上跑 | `$M claude-ctr disable <账号>` | 立刻；容器和网络在 10 分钟内的对账时删掉 |
| 全部回服务器上跑 | `$M claude-ctr disable` | 同上 |
| 回到旧版本 magpie | 先 `disable`，等容器删掉，再删 override 重启（见上） | — |

`recreate` 之后 `docker ps` 里一时找不到容器是正常的，发一轮请求就会出现。

**两套 magpie 不要同时开容器**：都用默认 brand 时，各自的对账会把对方的
`magpie-claude-*` 容器当成没有账号的删掉。只在一套上开，或给其中一套换 brand。
