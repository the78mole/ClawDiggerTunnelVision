# Webhooks behind Nginx Proxy Manager, step by step

Deutsche Fassung: [webhooks-nginx-proxy-manager_de.md](webhooks-nginx-proxy-manager_de.md)

This page goes through the setup in the order that has worked in a real installation, with a
check after every step. What webhooks are for and what every setting means is in
[Installation, Webhooks](installation.md#webhooks). It was tried with Nginx Proxy Manager 2.12.3,
which runs in Docker with `network_mode: host`.

The examples use these values, replace them with yours:

| Example | Meaning |
| --- | --- |
| `webhook.example.com` | the name on the internet that GitHub calls |
| `192.168.1.20` | address of the computer with ClawDigger that the proxy reaches |
| `8081` | port of the receiver |

The app comes last: only then does GitHub send something, and by then everything before it has
been checked.

## 1. Name and ports

`webhook.example.com` has to point to your connection to the internet, and the router has to pass
on the ports 80 and 443 to the proxy. Port 80 is needed for the certificate of Let's Encrypt.

```sh
dig +short webhook.example.com @1.1.1.1
```

A wildcard certificate for `*.example.com` covers `webhook.example.com`, but not a name with one
more part, such as `webhook.clawdigger.example.com`. Step 3 therefore requests a certificate of
its own.

## 2. Receiver

Create the secret, set the three lines in `.env` and start the receiver as described in
[Installation, Webhooks, step 1](installation.md#webhooks). For `CLAWDIGGER_WEBHOOK_ADDRESS`, take
the address that the proxy reaches. If the computer has a second network card for this, give it a
fixed address: Docker can only open the port if the address exists when it starts.

**Check**, on the computer of the proxy:

```sh
curl -s -o /dev/null -w '%{http_code}\n' -d '' http://192.168.1.20:8081/webhook    # 401
```

401 is right: the receiver answers and refuses a request without a signature.

## 3. Proxy host

In Nginx Proxy Manager, *Hosts*, *Proxy Hosts*, *Add Proxy Host*:

1. *Details*: domain name `webhook.example.com`, scheme `http`, `192.168.1.20`, port `8081`.
   *Cache Assets* and *Websockets Support* stay off. *Access List*: *Publicly Accessible*, the
   filter comes with the fourth point.
2. *Custom locations*: empty.
3. *SSL*: *Request a new SSL Certificate*, *Force SSL*, your e-mail address, agree to the terms of
   Let's Encrypt.
4. *Advanced*: the content of
   [deploy/nginx-proxy-manager.conf](../deploy/nginx-proxy-manager.conf). First compare its
   `allow` lines with today's addresses of GitHub:

   ```sh
   curl -s https://api.github.com/meta | jq -r '.hooks[] | "    allow \(.);"'
   ```

5. *Save*, then open the host once more and look at *SSL*. **With 2.12.3, *Force SSL* was off
   again** after the host was created together with a new certificate. Switch it on and save.

**Check**, on any computer except the proxy:

```sh
url=webhook.example.com
curl -s -o /dev/null -w '%{http_code}\n' "http://$url/webhook"             # 301, Force SSL works
curl -s -o /dev/null -w '%{http_code}\n' -d '' "https://$url/webhook"      # 403, you are not GitHub
curl -s -o /dev/null -w '%{http_code}\n' "https://$url/"                   # 404, nothing else is open
```

Then look into the log of the proxy host, `/data/logs/proxy-host-NUMBER_access.log` in the
container of the proxy. Visitors from the internet have to appear with their public address as
*Client*. If a private one stands there, see
[Installation, Webhooks, step 2](installation.md#webhooks), otherwise the filter refuses GitHub
as well.

Do not be surprised by strangers in this log. Every new certificate appears in public lists, and
the first scanners come within seconds. They get 404.

## 4. GitHub App

Open your app under [GitHub Apps](https://github.com/settings/apps), *Edit*.

1. *General*, *Webhook*: tick *Active*. *Webhook URL*: `https://webhook.example.com/webhook`.
2. *Secret*: the content of the file. This shows it, on the computer with ClawDigger:

   ```sh
   sudo cat secrets/webhook-secret
   ```

3. *SSL verification* stays on. *Save changes*. GitHub sends a first delivery at once.
4. *Permissions & events*, *Subscribe to events*: *Pull request*, *Issue comment* and *Pull request
   review thread*. *Save changes*. GitHub only offers *Issue comment* if the app has the permission
   *Issues* with *Read-only* or *Read and write*. If it is missing, set it first on the same page,
   save, and accept the new permission in the installation of the app. Without this event, commands
   work, but only when the service looks by itself.

**Check:** *Advanced*, *Recent Deliveries* shows `ping` with the answer 200. So the name, the
certificate, the filter and the secret are right. The receiver writes nothing into its log for it.

## 5. Try it

Write `@clawdigger help` into a pull request. If your app has another name, take the one from its
address `github.com/apps/NAME`: the service only reacts to that. The repository has to be in
`repositories` and in `publish`, and you need the right to give
[commands](installation.md#commands-in-a-pull-request). This starts no review and costs nothing.
*Recent Deliveries* then shows `issue_comment.created` with the answer 202, and the log names the
repository:

```sh
docker compose logs webhook    # msg="named by a webhook" repository=owner/name
```

Finally, restart the computer with ClawDigger once and check that
`docker compose ps` shows the receiver again.

## If something does not work

| What you see | Reason |
| --- | --- |
| *Recent Deliveries* shows no answer | Name, ports 80 and 443, or the certificate |
| 200 `nothing to do` for a command | The comment is not in a pull request, or a bot wrote it |
| 401 | The secret in the app is not the one in the file |
| 403 | The proxy does not take the sender for GitHub: addresses of GitHub have changed, or the proxy sees a private address |
| 404 | The URL in the app does not end with `/webhook` |
| 502 or 504 | The proxy does not reach the receiver, repeat the check of step 2 |
| 202, but no reaction | The repository is not in `repositories` or not in `publish`, the command names another app, or its author may not give commands. Otherwise `docker compose logs service`: if it complains about the volume `wake`, compare your `compose.yml` with the present one |

Until it is repaired, ClawDigger still looks by itself, see
[Installation, Webhooks](installation.md#webhooks).

**Change the secret:** create it once more as in step 2, `docker compose restart webhook`, and
enter it in the app. **Switch webhooks off:** remove the tick at *Active* in the app, then take
`webhook` out of `COMPOSE_PROFILES`, run `docker compose rm -sf webhook` and delete the proxy host.
