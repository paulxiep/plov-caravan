package status;

import billing.Billing;
import caravan.rpc.CallContext;
import caravan.rpc.Caravan;
import caravan.rpc.ClientOptions;
import caravan.rpc.RpcAuthError;
import caravan.rpc.RpcContractError;
import caravan.rpc.RpcTransportError;

/** What a Java caller is given for each status a proxy answers; ScalaCaller prints the same lines. */
public final class JavaCaller {
  private JavaCaller() {}

  public static void main(String[] args) throws Exception {
    for (boolean versionHeader : new boolean[] {false, true}) {
      for (int status : new int[] {401, 404, 503}) {
        try (FakeProxy proxy = new FakeProxy(status, versionHeader)) {
          System.out.println(status + (versionHeader ? ", version header: " : ", no version header: ") + call(proxy.url()));
        }
      }
    }
  }

  private static String call(String url) {
    try {
      Caravan.inProcess().blocking(Billing.WAGON, ClientOptions.defaults().withUrl(url)).charge(CallContext.background(), Billing.ChargeArgs.of("c1", 250));
      return "answered";
    } catch (RpcAuthError error) {
      return "auth status=" + error.status() + " code=\"" + error.code() + "\"";
    } catch (RpcContractError error) {
      return "contract status=" + error.status() + " code=\"" + error.code() + "\"";
    } catch (RpcTransportError error) {
      return "transport status=" + error.status() + " code=\"" + error.code() + "\"";
    }
  }
}
