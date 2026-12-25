package lint

import (
	"fmt"

	"github.com/devkit-infra/devkit/internal/thrift"
)

// checkRespShapes: a response carries data only, gateway or RPC.
//
// The {code, msg, data} envelope is not written in the IDL. A gateway method
// returns its data struct (common.Empty when there is none) and the handler
// ends with hertzx.OK / Fail, which add the envelope once, at the edge;
// apidoc documents it. An RPC method returns its data struct and a business
// failure is a BizStatusError. A code or msg field in a response struct
// would be a second error channel every caller has to check.
func checkRespShapes(rel string, shapes []thrift.Struct, api bool) []Finding {
	var out []Finding
	for _, sh := range shapes {
		for _, f := range sh.Fields {
			if (f.Name == "code" || f.Name == "msg") && !ignored(f.Source, "no-envelope") {
				how := "a business failure is `return nil, kerrors.NewBizStatusError(code, msg)`"
				if api {
					how = "the handler ends with hertzx.OK(c, &data) or hertzx.Fail(ctx, c, err), which add {code, msg, data} once; the method returns its data struct (common.Empty when there is none)"
				}
				out = append(out, Finding{rel, f.Line, "no-envelope", fmt.Sprintf("%s.%s: a response struct carries data only; %s", sh.Name, f.Name, how)})
			}
		}
	}
	return out
}
